package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	codexRPCCloseGrace   = 2 * time.Second
	codexRPCNotifyBuffer = 4096
)

var (
	errCodexRPCClosed            = errors.New("codex RPC closed")
	errCodexRPCFrameTooLong      = errors.New("codex RPC frame exceeds 32 MiB")
	errCodexRPCNotificationsFull = errors.New("codex RPC notification queue overflow")
)

type codexRPCError struct {
	Code    int64  `json:"code"`
	Message string `json:"message"`
}

func (e codexRPCError) Error() string {
	return fmt.Sprintf("codex RPC error %d: %s", e.Code, codexBoundedText(e.Message, codexErrorMaxBytes))
}

type codexNotification struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}
type codexRPCFrame struct {
	codexNotification
	ID     json.RawMessage `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *codexRPCError  `json:"error"`
}
type codexRPCWrite struct {
	frame []byte
	ctx   context.Context
	done  chan error
}

// The reader alone closes notifications and readerDone. Each pending call
// has a buffered reply slot, so a cancelled caller cannot stall the reader.
type codexRPC struct {
	cmd                                *exec.Cmd
	stdin                              io.WriteCloser
	stdout                             io.ReadCloser
	writes                             chan codexRPCWrite
	stopWriter, writerDone, readerDone chan struct{}
	nextID                             atomic.Uint64
	mu                                 sync.Mutex
	pending                            map[string]chan codexRPCFrame
	readerErr                          error
	notifications                      chan codexNotification
	closeOnce                          sync.Once
	closeErr                           error
}

func newCodexRPC(cmd *exec.Cmd, stdin io.WriteCloser, stdout io.ReadCloser) *codexRPC {
	r := &codexRPC{cmd: cmd, stdin: stdin, stdout: stdout,
		pending: make(map[string]chan codexRPCFrame),
		writes:  make(chan codexRPCWrite), stopWriter: make(chan struct{}),
		readerDone: make(chan struct{}), writerDone: make(chan struct{}),
		notifications: make(chan codexNotification, codexRPCNotifyBuffer)}
	go r.writeLoop()
	go r.readLoop()
	return r
}

// startCtx bounds initialization only. Once started, cancellation goes
// through turn/interrupt and group cleanup, never CommandContext's direct kill.
func startCodexRPC(startCtx context.Context, executable, cwd string) (*codexRPC, error) {
	return startCodexRPCWithEnv(startCtx, executable, cwd, filteredEnv(os.Environ(), "NONTICA_"), nil)
}

func startCodexRPCWithEnv(startCtx context.Context, executable, cwd string, env, extraArgs []string) (*codexRPC, error) {
	if strings.TrimSpace(executable) == "" {
		executable = "codex"
	}
	if err := startCtx.Err(); err != nil {
		return nil, err
	}
	args := []string{"app-server", "--listen", "stdio://"}
	args = append(args, extraArgs...)
	cmd := exec.Command(executable, args...)
	cmd.Dir = cwd
	cmd.Env = env
	configureProcessGroup(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("codex stdin: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("codex stdout: %w", err)
	}
	// Leave stderr at the exec default (null device). It can contain private
	// data, and a descendant holding the descriptor must not block Wait.
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start codex app-server: %w", err)
	}
	r := newCodexRPC(cmd, stdin, stdout)
	ctx, cancel := context.WithTimeout(startCtx, 30*time.Second)
	defer cancel()
	params := map[string]any{"clientInfo": map[string]string{"name": "nontica", "version": "dev"}}
	if err := r.Call(ctx, "initialize", params, nil); err != nil {
		return nil, errors.Join(fmt.Errorf("codex initialize: %w", err), r.Close())
	}
	if err := r.write(ctx, map[string]string{"method": "initialized"}); err != nil {
		return nil, errors.Join(fmt.Errorf("codex initialized: %w", err), r.Close())
	}
	return r, nil
}

func (r *codexRPC) Call(ctx context.Context, method string, params, result any) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	id := strconv.FormatUint(r.nextID.Add(1), 10)
	reply := make(chan codexRPCFrame, 1)
	r.mu.Lock()
	r.pending[id] = reply
	r.mu.Unlock()
	defer func() { r.mu.Lock(); delete(r.pending, id); r.mu.Unlock() }()
	if err := r.write(ctx, map[string]any{"id": id, "method": method, "params": params}); err != nil {
		return err
	}
	var frame codexRPCFrame
	select {
	case frame = <-reply:
	case <-ctx.Done():
		return ctx.Err()
	case <-r.readerDone:
		// An app-server can exit immediately after its last response.
		select {
		case frame = <-reply:
		default:
			return r.Err()
		}
	}
	if frame.Error != nil {
		return *frame.Error
	}
	if len(frame.Result) == 0 {
		return fmt.Errorf("codex %s: missing result", method)
	}
	if result != nil {
		if err := json.Unmarshal(frame.Result, result); err != nil {
			return fmt.Errorf("decode codex %s: %w", method, err)
		}
	}
	return nil
}

func (r *codexRPC) write(ctx context.Context, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	job := codexRPCWrite{frame: append(data, '\n'), ctx: ctx, done: make(chan error, 1)}
	select {
	case r.writes <- job:
	case <-ctx.Done():
		return ctx.Err()
	case <-r.readerDone:
		return r.Err()
	case <-r.stopWriter:
		return errCodexRPCClosed
	}
	select {
	case err := <-job.done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-r.stopWriter:
		return errCodexRPCClosed
	}
}
func (r *codexRPC) writeLoop() {
	defer close(r.writerDone)
	for {
		select {
		case job := <-r.writes:
			err := job.ctx.Err()
			if err == nil {
				_, err = r.stdin.Write(job.frame)
			}
			job.done <- err
		case <-r.stopWriter:
			return
		}
	}
}

func (r *codexRPC) readLoop() {
	defer close(r.readerDone)
	defer close(r.notifications)
	err := r.readFrames()
	r.mu.Lock()
	r.readerErr = err
	r.mu.Unlock()
}
func (r *codexRPC) readFrames() error {
	scanner := newAgentStreamScanner(r.stdout)
	for scanner.Scan() {
		if len(scanner.Bytes()) == 0 {
			continue
		}
		var frame codexRPCFrame
		if err := json.Unmarshal(scanner.Bytes(), &frame); err != nil {
			return fmt.Errorf("decode codex frame: %w", err)
		}
		switch {
		case frame.Method != "" && len(frame.ID) > 0:
			// Unknown server calls (including approval requests) fail closed.
			ctx, cancel := context.WithTimeout(context.Background(), codexRPCCloseGrace)
			err := r.write(ctx, map[string]any{"id": frame.ID, "error": codexRPCError{Code: -32601, Message: "unsupported server request"}})
			cancel()
			if err != nil {
				return fmt.Errorf("reply to codex server request: %w", err)
			}
		case frame.Method != "":
			select {
			case r.notifications <- frame.codexNotification:
			default:
				return errCodexRPCNotificationsFull
			}
		default:
			var id string
			if err := json.Unmarshal(frame.ID, &id); err != nil {
				return fmt.Errorf("invalid codex response id: %w", err)
			}
			r.mu.Lock()
			reply := r.pending[id]
			delete(r.pending, id)
			r.mu.Unlock()
			if reply != nil {
				reply <- frame
			}
		}
	}
	if err := scanner.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			return errCodexRPCFrameTooLong
		}
		return err
	}
	return io.EOF
}
func (r *codexRPC) Notifications() <-chan codexNotification { return r.notifications }
func (r *codexRPC) Err() error                              { r.mu.Lock(); defer r.mu.Unlock(); return r.readerErr }
func (r *codexRPC) PID() int                                { return r.cmd.Process.Pid }
func (r *codexRPC) Close() error {
	r.closeOnce.Do(func() { r.closeErr = r.shutdown() })
	return r.closeErr
}
func (r *codexRPC) shutdown() error {
	close(r.stopWriter)
	// A blocked pipe write can delay Close. The signal deadlines must still run.
	go func() { _ = r.stdin.Close() }()
	select {
	case <-r.readerDone:
	case <-time.After(codexRPCCloseGrace):
		signalProcessGroup(r.cmd, syscall.SIGTERM)
		select {
		case <-r.readerDone:
		case <-time.After(codexRPCCloseGrace):
			_ = r.stdout.Close()
		}
	}
	// EOF from the leader does not prove that its descendants exited.
	signalProcessGroup(r.cmd, syscall.SIGKILL)
	<-r.readerDone
	<-r.writerDone
	_ = r.cmd.Wait()
	releaseProcessGroup(r.cmd)
	if !waitProcessGroupGone(r.cmd, time.Second) {
		return fmt.Errorf("%w: codex process group %d", ErrCleanupUnconfirmed, r.PID())
	}
	return nil
}
