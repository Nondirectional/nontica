// Package daemon implements the machine agent that claims and runs tasks.
//
// Adapted from multica server/internal/daemon/daemon.go
// (https://github.com/multica-ai/multica), Copyright Index Labs (Hong Kong)
// Limited: pollLoop / runBatchPoller (slot-before-claim), watchTaskCancellation,
// heartbeatLoop and the terminal-report delivery path. Licensed under the
// Multica License; see LICENSE in the repository root.
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"nontica/internal/agent"
	"nontica/internal/protocol"
	"nontica/internal/version"
)

const (
	daemonClaimWakeupBuffer = 256
	taskSlotWaitTimeout     = 5 * time.Second
	taskMessageFlushEvery   = 150 * time.Millisecond
	taskMessageFlushSize    = 64
	toolOutputPreviewLimit  = 8192
	toolInputPreviewLimit   = 8192
	shutdownTaskWait        = 30 * time.Second
	// reregisterThrottle bounds how often a RuntimeGone heartbeat can trigger
	// the recovery re-registration, so a server-side outage cannot turn into a
	// registration storm from every runtime at once.
	reregisterThrottle = time.Minute
)

// Runtime is one provider runtime registered by this daemon.
type Runtime struct {
	ID            string
	Provider      string
	MaxConcurrent int32
}

// Daemon claims tasks and runs them through the agent backend.
type Daemon struct {
	cfg     Config
	logger  *slog.Logger
	client  *Client
	backend agent.Backend

	daemonID string

	mu       sync.RWMutex
	runtimes map[string]Runtime

	reports          *terminalReportStore
	cancelSignal     *taskSignal
	supplementSignal *taskSignal

	taskWG      sync.WaitGroup
	activeTasks atomic.Int32

	// rootCtx is the daemon lifetime context, stored so re-registration and
	// post-turn follow-up generation can run outside the call that noticed
	// the dead runtime / finished the task. Nil until Run.
	rootCtx   context.Context
	piVersion string

	// heartbeatStarted tracks runtimes whose heartbeat loop is running. A
	// re-registration can produce runtime ids that have none yet.
	heartbeatMu      sync.Mutex
	heartbeatStarted map[string]struct{}

	// processPIDs maps a running task to the pid of its agent process group so
	// a shutdown timeout can force-kill what the agent left behind.
	processMu   sync.Mutex
	processPIDs map[string]int

	reregisterMu   sync.Mutex
	lastReregister time.Time

	// runtimeSetCh is a coalescing nudge for the poller when the runtime set
	// changes (re-registration is not implemented in the MVP but the hook
	// keeps the shape of the loop honest).
	runtimeSetCh chan struct{}

	// commands probes pi for its command catalog (12-13-composer-slash-
	// commands); tests inject a stub.
	commands commandCatalogLister
	// commandRequests queues decoded daemon:request_commands payloads for the
	// one probe goroutine (commands.go): the WS reader only enqueues, so it
	// never blocks on a pi process.
	commandRequests chan protocol.DaemonRequestCommandsPayload
	// commandMu guards commandInflight, the merge key of the probe currently
	// running. A request for the same key is dropped: its answer is already on
	// the way and the server broadcasts it to every requester.
	commandMu       sync.Mutex
	commandInflight string

	// models probes pi for its available models; tests inject a stub.
	models piModelLister
	// modelsMu guards modelsJSON / modelsSent. modelsJSON is the last list the
	// probe returned (nil = never probed); modelsSent is whether the server
	// has accepted that exact list.
	modelsMu   sync.Mutex
	modelsJSON []byte
	modelsSent bool
	// modelsCond wakes the probe loop early (re-registration); capacity 1 so
	// notify is coalescing and never blocks.
	modelsCond chan struct{}

	// upgradeWaitLogged deduplicates the 426 Error log in pollLoop (R4.3):
	// claim retries every PollInterval, the log must appear once per episode.
	upgradeWaitLogged atomic.Bool
	// upgradeNoteMu / upgradeNoteKey dedupe the soft "update available" Info
	// across both heartbeat channels (R4.5): the key is self→latest, and a
	// changed latest re-arms the log.
	upgradeNoteMu  sync.Mutex
	upgradeNoteKey string
}

// New wires a daemon. The config is normalized so callers can pass a partial
// Config in tests.
func New(cfg Config, logger *slog.Logger, backend agent.Backend) *Daemon {
	if logger == nil {
		logger = slog.Default()
	}
	if backend == nil {
		backend = agent.NewPiBackend()
	}
	d := &Daemon{
		cfg:              cfg,
		logger:           logger,
		backend:          backend,
		runtimes:         make(map[string]Runtime),
		cancelSignal:     newTaskSignal(),
		supplementSignal: newTaskSignal(),
		runtimeSetCh:     make(chan struct{}, 1),
		heartbeatStarted: make(map[string]struct{}),
		processPIDs:      make(map[string]int),
		models:           &rpcModelProbe{logger: logger},
		modelsCond:       make(chan struct{}, 1),
		commands:         piCommandLister{},
		commandRequests:  make(chan protocol.DaemonRequestCommandsPayload, commandRequestBuffer),
	}
	d.cfg = d.normalizedConfig()
	return d
}

func (d *Daemon) normalizedConfig() Config {
	cfg := d.cfg
	if cfg.MaxConcurrent <= 0 {
		cfg.MaxConcurrent = DefaultMaxConcurrent
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = DefaultPollInterval
	}
	if cfg.HeartbeatInterval <= 0 {
		cfg.HeartbeatInterval = DefaultHeartbeatInterval
	}
	if cfg.ModelsRefreshInterval <= 0 {
		cfg.ModelsRefreshInterval = DefaultModelsRefreshInterval
	}
	if cfg.CancelPollInterval <= 0 {
		cfg.CancelPollInterval = DefaultCancelPollInterval
	}
	if cfg.PiExecutable == "" {
		cfg.PiExecutable = DefaultPiExecutable
	}
	if cfg.WorkspacesRoot == "" {
		if root, err := DefaultWorkspacesRoot(); err == nil {
			cfg.WorkspacesRoot = root
		}
	}
	return cfg
}

// Run starts the daemon and blocks until ctx is cancelled.
func (d *Daemon) Run(ctx context.Context) error {
	if err := d.cfg.Validate(); err != nil {
		return err
	}

	daemonID, err := LoadOrCreateDaemonID()
	if err != nil {
		return err
	}
	d.rootCtx = ctx
	d.daemonID = daemonID
	d.client = NewClient(d.cfg, daemonID, nil)
	d.reports = newTerminalReportStore(d.cfg, daemonID, d.logger)

	version, err := d.probeBackend(ctx)
	if err != nil {
		return err
	}
	d.piVersion = version
	if err := d.registerWithRetry(ctx, version); err != nil {
		return err
	}
	// Probe the model list as soon as the runtime exists so the first
	// heartbeat can already carry it.
	go d.modelProbeLoop(ctx)
	// Tasks still dispatched/running on this daemon's runtimes were claimed by
	// a previous process that died before reporting. No one else can be running
	// them, so fail them now and let the retry path take over instead of
	// waiting for the sweeper to notice the stale heartbeat.
	d.recoverOrphans(ctx)

	taskWakeups := make(chan taskWakeup, daemonClaimWakeupBuffer)
	// Command probes are serialized in their own goroutine (commands.go); it
	// exits with ctx, the same lifetime as the other loops.
	go d.commandProbeLoop(ctx)
	go d.heartbeatLoop(ctx)
	go d.taskWakeupLoop(ctx, taskWakeups)
	go d.reports.replayLoop(ctx, d.reports.wakeup, d.deliverTerminalReport)

	pollErr := d.pollLoop(ctx, taskWakeups)

	// Flush terminal reports with the daemon root context: a cancelled
	// shutdown ctx must not abort the final outbox pass.
	d.reports.flush(context.Background(), d.deliverTerminalReport, 5*time.Second)

	if ctx.Err() != nil {
		return nil
	}
	return pollErr
}

// probeBackend waits until the pi executable answers --version. The daemon
// does not register a runtime it cannot actually run.
func (d *Daemon) probeBackend(ctx context.Context) (string, error) {
	for {
		version, err := probePi(ctx, d.cfg.PiExecutable)
		if err == nil {
			return version, nil
		}
		d.logger.Error("pi backend unavailable; retrying", "executable", d.cfg.PiExecutable, "error", err)
		if err := sleepWithContext(ctx, 30*time.Second); err != nil {
			return "", err
		}
	}
}

func probePi(ctx context.Context, executable string) (string, error) {
	path, err := exec.LookPath(executable)
	if err != nil {
		return "", fmt.Errorf("pi executable not found: %w", err)
	}
	versionCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	output, err := exec.CommandContext(versionCtx, path, "--version").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("pi --version failed: %w: %s", err, strings.TrimSpace(string(output)))
	}
	version := strings.TrimSpace(string(output))
	if idx := strings.IndexByte(version, '\n'); idx >= 0 {
		version = strings.TrimSpace(version[:idx])
	}
	if version == "" {
		version = "unknown"
	}
	return version, nil
}

// registerRequest is the registration body for this daemon and its one pi
// runtime. It is rebuilt on every attempt so a re-registration reuses the
// probed version.
func (d *Daemon) registerRequest() protocol.DaemonRegisterRequest {
	return protocol.DaemonRegisterRequest{
		DaemonID:   d.daemonID,
		DeviceName: d.cfg.DeviceName,
		CLIVersion: d.piVersion,
		// DaemonVersion 是 nontica 自身构建版本（R2.2），与 pi 的 cli_version 分开。
		DaemonVersion: version.Version,
		Runtimes: []protocol.DaemonRegisterRuntime{{
			Provider:           "pi",
			CLIVersion:         d.piVersion,
			MaxConcurrentTasks: d.cfg.MaxConcurrent,
		}},
	}
}

func (d *Daemon) registerWithRetry(ctx context.Context, version string) error {
	if d.piVersion == "" {
		d.piVersion = version
	}
	upgradeLogged := false
	for {
		resp, err := d.client.Register(ctx, d.registerRequest())
		if err == nil {
			d.setRuntimes(resp.Runtimes)
			d.logger.Info("daemon registered", "daemon_id", d.daemonID, "runtimes", len(resp.Runtimes), "pi_version", version,
				"daemon_version", versionString())
			return nil
		}
		var up *upgradeRequiredError
		if errors.As(err, &up) {
			// 版本闸门 426（R4.2）：绝不返回错误 —— Run 退出会触发 systemd
			// Restart=on-failure 拉起、再 426、再拉起的重启风暴。等待升级是唯一
			// 正确行为：首条 Error 去重，之后按 server 指定的 Retry-After 睡眠。
			if !upgradeLogged {
				d.logger.Error("daemon version rejected by server; waiting for upgrade",
					"daemon_version", versionString(), "minimum", up.Version, "retry_after", up.RetryAfter,
					"hint", "upgrade with `make deploy-daemon`, or ask the server operator to lower NONTICA_MIN_DAEMON_VERSION")
				upgradeLogged = true
			}
			// sleepErr 而非 err：govet shadow（外层 err 在后面的失败日志里还要用）。
			if sleepErr := sleepWithContext(ctx, up.RetryAfter); sleepErr != nil {
				return sleepErr
			}
			continue
		}
		d.logger.Error("register daemon failed; retrying", "error", err)
		if err := sleepWithContext(ctx, d.cfg.PollInterval); err != nil {
			return err
		}
	}
}

// versionString hides the shadowing-prone bare identifier: registerWithRetry's
// parameter shadows the version package, so callers that need the BUILD version
// go through this helper instead.
func versionString() string { return version.String() }

func (d *Daemon) setRuntimes(registered []protocol.RegisteredRuntime) {
	d.mu.Lock()
	runtimes := make(map[string]Runtime, len(registered))
	for _, rt := range registered {
		runtimes[rt.ID] = Runtime{ID: rt.ID, Provider: rt.Provider, MaxConcurrent: rt.MaxConcurrentTasks}
	}
	d.runtimes = runtimes
	d.mu.Unlock()
	d.startRuntimeHeartbeats()
	select {
	case d.runtimeSetCh <- struct{}{}:
	default:
	}
}

// startRuntimeHeartbeats launches a heartbeat loop for every runtime that does
// not have one yet. Re-registration can hand out new runtime ids, and those
// must keep the fresh row online.
func (d *Daemon) startRuntimeHeartbeats() {
	ctx := d.rootCtx
	if ctx == nil {
		return
	}
	for _, rt := range d.runtimeSnapshot() {
		if d.markHeartbeatStarted(rt.ID) {
			go d.runRuntimeHeartbeat(ctx, rt.ID)
		}
	}
}

func (d *Daemon) markHeartbeatStarted(runtimeID string) bool {
	d.heartbeatMu.Lock()
	defer d.heartbeatMu.Unlock()
	if _, ok := d.heartbeatStarted[runtimeID]; ok {
		return false
	}
	d.heartbeatStarted[runtimeID] = struct{}{}
	return true
}

func (d *Daemon) runtimeIDs() []string {
	d.mu.RLock()
	ids := make([]string, 0, len(d.runtimes))
	for id := range d.runtimes {
		ids = append(ids, id)
	}
	d.mu.RUnlock()
	sort.Strings(ids)
	return ids
}

func (d *Daemon) hasRuntime(runtimeID string) bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	_, ok := d.runtimes[runtimeID]
	return ok
}

func (d *Daemon) runtimeSnapshot() []Runtime {
	d.mu.RLock()
	out := make([]Runtime, 0, len(d.runtimes))
	for _, rt := range d.runtimes {
		out = append(out, rt)
	}
	d.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// heartbeatLoop sends an HTTP heartbeat per runtime. The WS heartbeat runs in
// parallel; the MVP deliberately does not suppress the HTTP tick.
func (d *Daemon) heartbeatLoop(ctx context.Context) {
	d.startRuntimeHeartbeats()
	<-ctx.Done()
}

// recoverOrphans asks the server to fail any task still bound to this daemon's
// runtimes. Failures are logged only: the regular sweeper is the safety net.
func (d *Daemon) recoverOrphans(ctx context.Context) {
	for _, runtimeID := range d.runtimeIDs() {
		recoverCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		recovered, err := d.client.RecoverOrphans(recoverCtx, runtimeID)
		cancel()
		if err != nil {
			if ctx.Err() == nil {
				d.logger.Warn("recover orphaned tasks failed", "runtime_id", runtimeID, "error", err)
			}
			continue
		}
		if recovered > 0 {
			d.logger.Warn("recovered orphaned tasks left by a previous daemon run",
				"runtime_id", runtimeID, "tasks", recovered)
		}
	}
}

// requestReregister re-registers after the server reported the runtime row
// gone. A one-minute throttle keeps a server-side purge from turning every
// heartbeat into a registration storm.
func (d *Daemon) requestReregister(runtimeID string) {
	if !d.hasRuntime(runtimeID) {
		// A leftover heartbeat loop for an id that re-registration already
		// replaced must not trigger another registration.
		return
	}
	d.reregisterMu.Lock()
	if time.Since(d.lastReregister) < reregisterThrottle {
		d.reregisterMu.Unlock()
		return
	}
	d.lastReregister = time.Now()
	d.reregisterMu.Unlock()

	d.logger.Warn("runtime is gone server-side; re-registering", "runtime_id", runtimeID)
	go d.reregister()
}

func (d *Daemon) reregister() {
	ctx := d.rootCtx
	if ctx == nil || d.client == nil {
		return
	}
	regCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	resp, err := d.client.Register(regCtx, d.registerRequest())
	if err != nil {
		if ctx.Err() == nil {
			d.logger.Warn("re-register daemon failed", "error", err)
		}
		return
	}
	d.setRuntimes(resp.Runtimes)
	d.logger.Info("daemon re-registered", "daemon_id", d.daemonID, "runtimes", len(resp.Runtimes))
	// A fresh runtime row has an empty model list; re-probe so the next
	// heartbeat restores it.
	d.notifyModelsProbe()
}

func (d *Daemon) runRuntimeHeartbeat(ctx context.Context, runtimeID string) {
	interval := d.cfg.HeartbeatInterval
	// Jitter the first tick so many runtimes do not pile onto the server.
	if jitter := time.Duration(rand.Int63n(int64(interval))); jitter > 0 {
		if err := sleepWithContext(ctx, jitter); err != nil {
			return
		}
	}

	tick := func() {
		raw := d.pendingModels()
		var models []protocol.RuntimeModel
		if len(raw) > 0 {
			// pendingModels returns our own marshalled bytes; a decode error is
			// impossible unless the struct changes under us, in which case the
			// worst case is one heartbeat without models.
			_ = json.Unmarshal(raw, &models)
		}
		ack, err := d.client.Heartbeat(ctx, runtimeID, models)
		if err != nil {
			if ctx.Err() == nil {
				d.logger.Warn("heartbeat failed", "runtime_id", runtimeID, "error", err)
			}
			return
		}
		// Only an ack for a runtime the server still knows accepted the body.
		// A gone ack returns before anything is written; the list stays pending
		// for the runtime id the re-registration hands out.
		if ack == nil || !ack.RuntimeGone {
			d.markModelsReported(raw)
		}
		if ack != nil {
			d.handleHeartbeatAck(*ack)
		}
	}

	tick()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			tick()
		}
	}
}

// pollLoop supervises the batch poller and owns graceful shutdown of the
// in-flight task set.
func (d *Daemon) pollLoop(ctx context.Context, taskWakeups <-chan taskWakeup) error {
	maxConcurrent := d.cfg.MaxConcurrent
	sem := newTaskSlotSemaphore(maxConcurrent)
	wakeup := make(chan struct{}, 1)

	pollerCtx, pollerCancel := context.WithCancel(ctx)
	pollerDone := make(chan struct{})
	go func() {
		defer close(pollerDone)
		d.runBatchPoller(pollerCtx, ctx, sem, wakeup)
	}()

	for {
		select {
		case <-ctx.Done():
			d.logger.Info("poll loop stopping, waiting for in-flight tasks", "max_wait", shutdownTaskWait.String())
			pollerCancel()
			<-pollerDone
			d.waitForTaskCleanup(shutdownTaskWait)
			return ctx.Err()
		case <-d.runtimeSetCh:
			signalPollerWakeup(wakeup)
		case <-taskWakeups:
			signalPollerWakeup(wakeup)
		}
	}
}

// runBatchPoller claims work for free slots and dispatches one goroutine per
// task. Slot-before-claim ensures a claimed task has execution capacity.
func (d *Daemon) runBatchPoller(pollerCtx, taskCtx context.Context, sem chan int, wakeup chan struct{}) {
	releaseSlots := func(slots []int) {
		for _, slot := range slots {
			sem <- slot
		}
	}

	for {
		if pollerCtx.Err() != nil {
			return
		}

		runtimeIDs := d.runtimeIDs()
		if len(runtimeIDs) == 0 {
			if err := sleepWithContextOrWakeup(pollerCtx, d.cfg.PollInterval, wakeup); err != nil {
				return
			}
			continue
		}

		slot, acquired, woke, err := waitForTaskSlot(pollerCtx, sem, wakeup, taskSlotWaitTimeout)
		if err != nil {
			return
		}
		if !acquired {
			if woke {
				continue
			}
			if err = sleepWithContextOrWakeup(pollerCtx, d.cfg.PollInterval, wakeup); err != nil {
				return
			}
			continue
		}
		slots := append([]int{slot}, drainAvailableSlots(sem, cap(sem)-1)...)

		claim, err := d.client.ClaimTasks(pollerCtx, runtimeIDs, len(slots))
		if err != nil {
			releaseSlots(slots)
			var up *upgradeRequiredError
			if errors.As(err, &up) {
				// 闸门在运行中途拧紧（R4.3）：同样等待而非退出 —— pollLoop 返回
				// 就是 daemon 主循环结束。心跳失败只 warn，claim 是唯一每 5s 刷
				// 一条日志的路径，必须按 Retry-After 静默等待。首条 Error 用
				// atomic.Bool 去重。
				if !d.upgradeWaitLogged.Swap(true) {
					d.logger.Error("daemon version rejected by server; waiting for upgrade",
						"daemon_version", versionString(), "minimum", up.Version, "retry_after", up.RetryAfter,
						"hint", "upgrade with `make deploy-daemon`, or ask the server operator to lower NONTICA_MIN_DAEMON_VERSION")
				}
				// waitErr 而非 err：govet shadow（外层 err 在下面的 warn 里还要用）。
				if waitErr := sleepWithContextOrWakeup(pollerCtx, up.RetryAfter, wakeup); waitErr != nil {
					return
				}
				continue
			}
			if pollerCtx.Err() == nil {
				d.logger.Warn("claim tasks failed", "error", err)
			}
			if err := sleepWithContextOrWakeup(pollerCtx, d.cfg.PollInterval, wakeup); err != nil {
				return
			}
			continue
		}

		dispatched := 0
		for i := range claim.Tasks {
			if i >= len(slots) {
				break
			}
			task := claim.Tasks[i]
			taskSlot := slots[i]
			d.logger.Info("task received", "task_id", task.ID, "runtime_id", task.RuntimeID, "priority", task.Priority)
			d.taskWG.Add(1)
			d.activeTasks.Add(1)
			go func(task protocol.ClaimedTask, taskSlot int) {
				defer d.taskWG.Done()
				defer d.activeTasks.Add(-1)
				defer func() {
					sem <- taskSlot
					signalPollerWakeup(wakeup)
				}()
				// A panic in one task must not take the daemon down: recover,
				// report it as a failed run, and let the slot release defers
				// above run as usual.
				defer func() {
					if r := recover(); r != nil {
						d.logger.Error("task panicked",
							"task_id", task.ID,
							"runtime_id", task.RuntimeID,
							"panic", r,
							"stack", string(debug.Stack()),
						)
						failCtx, cancel := context.WithTimeout(context.WithoutCancel(taskCtx), 10*time.Second)
						defer cancel()
						_ = d.client.FailTask(failCtx, task.ID, protocol.TaskFailRequest{
							Error:         fmt.Sprintf("daemon panic: %v", r),
							FailureReason: "agent_error",
						})
					}
				}()
				d.handleTask(taskCtx, task)
			}(task, taskSlot)
			dispatched++
		}
		if dispatched < len(slots) {
			releaseSlots(slots[dispatched:])
		}

		// A full batch likely means more work is queued; claim again right
		// away. Otherwise wait for a hint or the fallback poll interval.
		if dispatched > 0 && dispatched == len(slots) {
			continue
		}
		if err := sleepWithContextOrWakeup(pollerCtx, d.cfg.PollInterval, wakeup); err != nil {
			return
		}
	}
}

// handleTask runs one claimed task from environment setup to terminal report.
//
// The task runs directly in task.Cwd: nontica never creates, switches or
// removes git worktrees or branches. Isolation, if wanted, is the caller's
// (point cwd at a prepared worktree) or the agent's (open one itself) decision.
func (d *Daemon) handleTask(ctx context.Context, task protocol.ClaimedTask) {
	taskLog := d.logger.With("task_id", task.ID, "runtime_id", task.RuntimeID)

	workDir := strings.TrimSpace(task.Cwd)
	if workDir == "" {
		taskLog.Error("task has no cwd")
		d.reportTerminal(ctx, terminalReportKindFail, task.ID, d.interruptedFailure(
			ctx, task.ID, taskLog,
			"task has no cwd",
			"agent_error",
			"",
			"",
			"",
		))
		return
	}

	// The turn of a project-less conversation (since 11-30) runs in the
	// workspace directory the server derived; nobody creates that directory
	// for the user, so the daemon does — only for tasks without a project, and
	// only the path the server sent.
	if task.ProjectID == "" && task.ConversationID != "" {
		if mkErr := os.MkdirAll(workDir, 0o755); mkErr != nil {
			taskLog.Error("create workspace dir failed", "cwd", workDir, "error", mkErr)
			d.reportTerminal(ctx, terminalReportKindFail, task.ID, d.interruptedFailure(
				ctx, task.ID, taskLog,
				"create workspace dir: "+mkErr.Error(),
				"agent_error",
				workDir,
				"",
				"",
			))
			return
		}
	}

	// Since 11-29-workspace-project the cwd is a project's root_path, whose
	// existence the server deliberately does not check (it may run on another
	// machine than the runtime). Fail here with a message that names the
	// project path instead of letting os.StartProcess surface a bare
	// "chdir …: no such file or directory" from inside the pi backend.
	if info, statErr := os.Stat(workDir); statErr != nil || !info.IsDir() {
		taskLog.Error("project root_path does not exist on this runtime", "cwd", workDir, "error", statErr)
		d.reportTerminal(ctx, terminalReportKindFail, task.ID, d.interruptedFailure(
			ctx, task.ID, taskLog,
			"project root_path does not exist on this runtime: "+workDir,
			"agent_error",
			workDir,
			"",
			"",
		))
		return
	}

	// Decided here, before anything is written: whether the issue-tools
	// extension will be injected below (conversation turn or issue run, plus
	// human token). The task brief is built later, once the context files are
	// on disk (see below).
	issueToolsEnabled := (task.ConversationID != "" || task.IssueID != "") && strings.TrimSpace(d.cfg.HumanToken) != ""
	// Declared explicitly because the prompt-file write (which used to declare
	// it) now happens further down, after StartTask.
	var err error
	// Both extensions are static files unpacked into ~/.nontica/extensions/
	// (see extension_assets.go) and loaded with -e; what varies per run is the
	// configuration, which reaches the module through NONTICA_* environment
	// variables collected in taskEnv below. Nothing per-task is rendered, so
	// no credential is ever written to disk and nothing needs cleaning up
	// when the run ends.
	taskEnv := []string(nil)

	// Agent-scoped MCP servers reach pi through the static nontica-mcp.js:
	// the extension file is shared, and this run's server list rides along in
	// NONTICA_MCP_SERVERS. Why an extension and not mcp.json: pi has no flag
	// for an MCP config file — its only inputs are ~/.pi/agent/mcp.json and
	// <cwd>/.pi/mcp.json (which needs project trust), so the choice was
	// between dropping a file into the user's repository and relocating the
	// daemon user's Pi dir (auth.json and credentials move with it). -e is the
	// one channel that reaches the builtin MCP support without touching
	// either; --no-extensions leaves -e paths loaded, and `-e builtin:mcp`
	// re-enables just the builtin connector, which is off by default.
	//
	// The gate is explicit per agent: a server runs an arbitrary command on
	// this runtime, so an enabled flag on the server side is not enough to
	// make the daemon run it. Inheriting the daemon user's Pi MCP config is a
	// separate, equally explicit gate (InheritPiMCP below).
	mcpExtPath := ""
	if task.AgentMCPEnabled && len(task.AgentMCPServers) > 0 {
		mcpExtPath, err = ensureMCPExtensionPath(taskLog)
		if err != nil {
			taskLog.Error("unpack mcp extension failed", "error", err)
			d.reportTerminal(ctx, terminalReportKindFail, task.ID, d.interruptedFailure(
				ctx, task.ID, taskLog,
				"unpack mcp extension: "+err.Error(),
				"agent_error",
				workDir,
				"",
				"",
			))
			return
		}
		mcpJSON, mcpErr := mcpServersEnvJSON(task.AgentMCPServers)
		if mcpErr != nil {
			taskLog.Error("render mcp servers env failed", "error", mcpErr)
			d.reportTerminal(ctx, terminalReportKindFail, task.ID, d.interruptedFailure(
				ctx, task.ID, taskLog,
				"render mcp servers env: "+mcpErr.Error(),
				"agent_error",
				workDir,
				"",
				"",
			))
			return
		}
		taskEnv = append(taskEnv, "NONTICA_MCP_SERVERS="+mcpJSON)
	}

	// Conversation turns and issue runs get the issue tools (nontica_create_issue
	// / nontica_run_issue / nontica_api) through the static
	// nontica-issue-tools.js, which calls the human API with the daemon's
	// human token read from its environment. Without a token the tools cannot
	// authenticate and are not injected at all; the brief then says so instead
	// of letting the model call a tool that would 401.
	//
	// The values are passed through as-is (the module strips a trailing slash
	// off the server URL itself); env is per-process, so the token stays out
	// of the shared extension file and out of the task's cwd.
	issueToolPath := ""
	if issueToolsEnabled {
		issueToolPath, err = ensureIssueToolExtensionPath(taskLog)
		if err != nil {
			taskLog.Error("unpack issue-tools extension failed", "error", err)
			d.reportTerminal(ctx, terminalReportKindFail, task.ID, d.interruptedFailure(
				ctx, task.ID, taskLog,
				"unpack issue-tools extension: "+err.Error(),
				"agent_error",
				workDir,
				"",
				"",
			))
			return
		}
		taskEnv = append(taskEnv,
			"NONTICA_SERVER_URL="+d.cfg.ServerURL,
			"NONTICA_TOKEN="+d.cfg.HumanToken,
			"NONTICA_WORKSPACE_ID="+task.WorkspaceID,
			"NONTICA_PROJECT_ID="+task.ProjectID,
			"NONTICA_PROJECT_ROOT="+workDir,
			"NONTICA_CONVERSATION_ID="+task.ConversationID,
			"NONTICA_ISSUE_ID="+task.IssueID,
			"NONTICA_TASK_ID="+task.ID,
			"NONTICA_AGENT_ID="+task.AgentID,
		)
	}

	if err = d.client.StartTask(ctx, task.ID, task.RuntimeID, task.DispatchedAt); err != nil {
		switch {
		case errors.Is(err, ErrStaleClaim):
			taskLog.Info("task claim is stale; dropping the task")
			return
		case errors.Is(err, ErrCancelRequested):
			// The server asked for cancellation before the claim started: ack
			// it instead of launching pi at all.
			taskLog.Info("task cancel requested before start; acknowledging cancellation")
			d.reportTerminal(ctx, terminalReportKindCancelAck, task.ID, protocol.TaskCancelAckRequest{
				WorkDir: workDir,
			})
			return
		}
		taskLog.Error("start task failed", "error", err)
		d.reportTerminal(ctx, terminalReportKindFail, task.ID, d.interruptedFailure(
			ctx, task.ID, taskLog,
			"start task: "+err.Error(),
			"agent_error",
			workDir,
			"",
			"",
		))
		return
	}

	// Context files are materialised only after StartTask succeeded: a stale
	// claim or a pre-start cancel must never touch the user's directory.
	//
	// The task brief used to be written before StartTask. It now comes after
	// this call because the brief's "Context files" section needs the result:
	// which images actually reach the model (they are marked as already seen)
	// and which claimed images were downgraded to plain files (the agent has to
	// read those itself). Both writers are still strictly pre-Execute, and a
	// failure at either point still fails the run with agent_error before pi
	// starts.
	images, dropped, err := writeContextFiles(taskLog, workDir, task)
	if err != nil {
		taskLog.Error("write context files failed", "error", err)
		d.reportTerminal(ctx, terminalReportKindFail, task.ID, d.interruptedFailure(
			ctx, task.ID, taskLog,
			"write context files: "+err.Error(),
			"agent_error",
			workDir,
			"",
			"",
		))
		return
	}

	promptFiles, err := writePromptFiles(taskLog, task, briefOptions{
		conversation: task.ConversationID != "",
		issue:        task.IssueID != "",
		issueTools:   issueToolsEnabled,
		projectless:  task.ConversationID != "" && task.ProjectID == "",
		unattended:   task.Source == "auto",
	}, dropped)
	if err != nil {
		taskLog.Error("write task prompt files failed", "error", err)
		d.reportTerminal(ctx, terminalReportKindFail, task.ID, d.interruptedFailure(
			ctx, task.ID, taskLog,
			"write task prompt files: "+err.Error(),
			"agent_error",
			workDir,
			"",
			"",
		))
		return
	}
	defer removePromptFiles(taskLog, promptFiles)

	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()
	go d.watchTaskCancellation(runCtx, task.ID, cancelRun, taskLog)

	// The session file the run resumes. Issue runs degrade once (design
	// 12-03 §4.2): a resume attempt whose Execute fails (corrupt JSONL, stale
	// flock, anything — no error-string matching) retries once on a fresh
	// issue-<issue>-<agent>-<task>.jsonl file; a first session is not retried.
	sessionPath := ""
	degradePath := ""
	if home, homeErr := homeDir(); homeErr == nil {
		sessionPath = sessionPathFor(home, task)
		if task.IssueSessionPath != "" {
			degradePath = issueDegradeSessionPath(home, task)
		}
	}

	session, err := d.executeTaskAttempt(runCtx, task, workDir, sessionPath, promptFiles, mcpExtPath, issueToolPath, taskEnv, images)
	if err != nil && degradePath != "" {
		taskLog.Warn("issue session resume failed; degrading to a fresh session file",
			"task_id", task.ID,
			"old_session_path", sessionPath,
			"new_session_path", degradePath,
			"error", err,
		)
		sessionPath = degradePath
		session, err = d.executeTaskAttempt(runCtx, task, workDir, sessionPath, promptFiles, mcpExtPath, issueToolPath, taskEnv, images)
	}
	if err != nil {
		taskLog.Error("agent execute failed", "error", err)
		d.reportTerminal(ctx, terminalReportKindFail, task.ID, d.interruptedFailure(
			ctx, task.ID, taskLog,
			err.Error(),
			classifyExecuteFailure(err),
			workDir,
			sessionPath,
			filepath.Base(sessionPath),
		))
		return
	}
	d.trackTaskProcess(task.ID, session.Pid)
	defer d.untrackTaskProcess(task.ID)

	supplementCtx, stopSupplements := context.WithCancel(runCtx)
	supplementDone := make(chan struct{})
	go func() {
		defer close(supplementDone)
		d.supplementLoop(supplementCtx, task.ID, session, taskLog)
	}()

	result := d.consumeSession(runCtx, task.ID, session, taskLog)
	stopSupplements()
	<-supplementDone

	taskLog.Info("agent finished", "status", result.Status, "duration_ms", result.DurationMs)
	d.finishTask(ctx, task.ID, workDir, filepath.Base(sessionPath), result, ctx.Err() != nil, taskLog)

	// Session-free helper runs after a completed turn (12-01 follow-up
	// suggestions, 12-11 conversation title). They take no task slot and are
	// not counted in activeTasks, but taskWG makes shutdown wait for them and
	// trackTaskProcess lets the shutdown kill them. They must outlive this
	// task's ctx (cancelled by the caller on return), hence the daemon lifetime
	// context, and they share one goroutine so two helper pi processes never
	// compete with each other for this machine.
	wantsFollowup := result.Status == agent.StatusCompleted && task.ConversationID != "" && task.AgentFollowupSuggestions
	wantsTitle := result.Status == agent.StatusCompleted && task.ConversationNeedsTitle
	if wantsFollowup || wantsTitle {
		helperCtx := d.rootCtx
		if helperCtx == nil {
			helperCtx = context.WithoutCancel(ctx)
		}
		d.taskWG.Add(1)
		go func() {
			defer d.taskWG.Done()
			// Title first: it is the first turn's user-visible outcome.
			if wantsTitle {
				d.runConversationTitle(helperCtx, task, workDir, taskLog)
			}
			if wantsFollowup {
				d.runFollowupSuggestions(helperCtx, task, workDir, taskLog)
			}
		}()
	}
}

// interruptedFailure adjusts a failure report for a run cut short by the
// daemon's own shutdown. The task did not fail; the process hosting it did, so
// the failure is retryable instead of charging it to the agent.
func (d *Daemon) interruptedFailure(
	ctx context.Context,
	taskID string,
	taskLog *slog.Logger,
	errorText, failureReason, workDir, sessionID, sessionFile string,
) protocol.TaskFailRequest {
	if ctx.Err() != nil && !d.serverCancelRequested(ctx, taskID) {
		taskLog.Warn("daemon shutting down mid-task; reporting a retryable failure")
		return protocol.TaskFailRequest{
			Error:         "execution cancelled: daemon shutdown",
			FailureReason: "runtime_recovery",
			SessionID:     sessionID,
			SessionFile:   sessionFile,
			WorkDir:       workDir,
		}
	}
	return protocol.TaskFailRequest{
		Error:         errorText,
		FailureReason: failureReason,
		SessionID:     sessionID,
		SessionFile:   sessionFile,
		WorkDir:       workDir,
	}
}

// serverCancelRequested asks the server whether this task is being cancelled.
// It deliberately ignores the daemon context so shutdown paths can still read
// the authoritative state.
func (d *Daemon) serverCancelRequested(ctx context.Context, taskID string) bool {
	statusCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	status, err := d.client.GetTaskStatus(statusCtx, taskID)
	return err == nil && status != nil && status.CancelRequested
}

// trackTaskProcess remembers the agent process group of a running task.
func (d *Daemon) trackTaskProcess(taskID string, pid int) {
	if pid <= 0 {
		return
	}
	d.processMu.Lock()
	d.processPIDs[taskID] = pid
	d.processMu.Unlock()
}

func (d *Daemon) untrackTaskProcess(taskID string) {
	d.processMu.Lock()
	delete(d.processPIDs, taskID)
	d.processMu.Unlock()
}

// killTrackedProcesses force-kills the agent process groups still registered.
// Used only when the shutdown grace expired with tasks still running.
func (d *Daemon) killTrackedProcesses() {
	d.processMu.Lock()
	pids := make(map[string]int, len(d.processPIDs))
	for id, pid := range d.processPIDs {
		pids[id] = pid
	}
	d.processMu.Unlock()
	if len(pids) == 0 {
		return
	}
	slog.Error("killing task process groups after shutdown timeout", "tasks", len(pids))
	for taskID, pid := range pids {
		if err := agent.KillProcessGroup(pid); err != nil {
			slog.Warn("kill task process group failed", "task_id", taskID, "pid", pid, "err", err)
			continue
		}
		slog.Warn("killed task process group", "task_id", taskID, "pid", pid)
	}
}

// consumeSession forwards the transcript and returns the terminal result.
func (d *Daemon) consumeSession(runCtx context.Context, taskID string, session *agent.Session, taskLog *slog.Logger) agent.Result {
	var batch []protocol.TaskMessage
	var seq int32

	flush := func() {
		if len(batch) == 0 {
			return
		}
		// Reporting must survive a cancelled run context: the transcript of a
		// cancelled task is still useful. Bound each batch with its own timeout.
		flushCtx, cancel := context.WithTimeout(context.WithoutCancel(runCtx), 6*time.Second)
		err := d.client.ReportTaskMessages(flushCtx, taskID, batch)
		cancel()
		if err != nil {
			taskLog.Warn("report task messages failed", "error", err, "count", len(batch))
		}
		batch = nil
	}

	ticker := time.NewTicker(taskMessageFlushEvery)
	defer ticker.Stop()

	messages := session.Messages

	for {
		select {
		case msg, ok := <-messages:
			if !ok {
				flush()
				result, resultOK := <-session.Result
				if !resultOK {
					return agent.Result{Status: agent.StatusFailed, Error: "agent produced no result"}
				}
				return result
			}
			seq++
			batch = append(batch, taskMessageFromAgent(taskID, seq, msg))
			if len(batch) >= taskMessageFlushSize {
				flush()
			}
		case <-ticker.C:
			flush()
		case <-runCtx.Done():
			flush()
			// Do not return immediately: the backend publishes the authoritative
			// result (final output, usage, failure reason) shortly after the
			// process group is signalled. Lose it only after a bounded wait.
			finalizedAfterCancel := time.After(10 * time.Second)
			for {
				select {
				case msg, ok := <-messages:
					if !ok {
						messages = nil
						continue
					}
					seq++
					batch = append(batch, taskMessageFromAgent(taskID, seq, msg))
					if len(batch) >= taskMessageFlushSize {
						flush()
					}
				case result, resultOK := <-session.Result:
					flush()
					if !resultOK {
						return agent.Result{Status: agent.StatusFailed, Error: "agent produced no result"}
					}
					return result
				case <-finalizedAfterCancel:
					flush()
					taskLog.Error("backend did not finalize after run cancellation; abandoning the result")
					return agent.Result{Status: agent.StatusAborted, Error: "backend did not finalize after cancellation"}
				}
			}
		}
	}
}

func taskMessageFromAgent(taskID string, seq int32, msg agent.Message) protocol.TaskMessage {
	out := protocol.TaskMessage{
		IdempotencyKey: fmt.Sprintf("%s:%d", taskID, seq),
		Seq:            seq,
		Type:           string(msg.Type),
		Tool:           msg.Tool,
		CallID:         msg.CallID,
		Content:        msg.Content,
		Output:         msg.Output,
	}
	if msg.Input != nil {
		if encoded, err := json.Marshal(msg.Input); err == nil {
			preview, truncated := truncateRunes(string(encoded), toolInputPreviewLimit)
			if truncated {
				// The column is jsonb, so a sliced JSON document would be
				// rejected; wrap the preview in a valid envelope instead.
				wrapped, wrapErr := json.Marshal(map[string]any{
					"truncated": true,
					"preview":   preview,
				})
				if wrapErr == nil {
					out.Input = wrapped
				}
			} else {
				out.Input = encoded
			}
		}
	}
	if msg.Type == agent.MessageToolResult {
		preview, truncated := truncateRunes(msg.Output, toolOutputPreviewLimit)
		out.Output = preview
		out.OutputTruncated = &truncated
	}
	return out
}

func truncateRunes(s string, limit int) (string, bool) {
	if limit <= 0 || utf8.RuneCountInString(s) <= limit {
		return s, false
	}
	runes := []rune(s)
	return string(runes[:limit]), true
}

// supplementFallbackInterval is the supplement poll cadence when no wakeup
// arrives: the WS hint (daemon:task_supplement_available) is the fast path and
// this ticker only covers a socket outage or a lost hint.
const supplementFallbackInterval = 30 * time.Second

// supplementLoop delivers steering messages while the agent is live. Each
// round subscribes to the per-task supplement signal before polling so a hint
// that lands mid-poll is never missed; the woken channel is single-use, hence
// the re-subscribe at the top of every iteration. The ticker is the fallback.
func (d *Daemon) supplementLoop(ctx context.Context, taskID string, session *agent.Session, taskLog *slog.Logger) {
	ticker := time.NewTicker(supplementFallbackInterval)
	defer ticker.Stop()
	for {
		wake, unsubscribe := d.supplementSignal.subscribe(taskID)
		d.pollSupplements(ctx, taskID, session, taskLog)
		select {
		case <-ctx.Done():
			unsubscribe()
			return
		case <-wake:
		case <-ticker.C:
		}
		unsubscribe()
	}
}

func (d *Daemon) pollSupplements(ctx context.Context, taskID string, session *agent.Session, taskLog *slog.Logger) {
	supplements, err := d.client.ClaimSupplements(ctx, taskID)
	if err != nil {
		if ctx.Err() == nil {
			taskLog.Debug("claim supplements failed", "error", err)
		}
		return
	}
	for _, supplement := range supplements {
		status := "rejected"
		ready := session.SupplementReady == nil || session.SupplementReady()
		if ready && session.Supplement != nil {
			if err := session.Supplement(ctx, supplement.Message); err == nil {
				status = "delivered"
			} else {
				taskLog.Warn("deliver supplement failed", "supplement", supplement.ID, "error", err)
			}
		}
		if err := d.client.AckSupplement(ctx, taskID, supplement.ID, status); err != nil {
			taskLog.Warn("ack supplement failed", "supplement", supplement.ID, "error", err)
		}
	}
}

// watchTaskCancellation polls the server and cancels the run when the task
// reaches a terminal state or asks for cancellation. cancelSignal (a taskSignal) wakes it
// immediately when the server pushes a hint.
func (d *Daemon) watchTaskCancellation(ctx context.Context, taskID string, cancel context.CancelFunc, taskLog *slog.Logger) {
	ticker := time.NewTicker(d.cfg.CancelPollInterval)
	defer ticker.Stop()

	for {
		wake, unsubscribe := d.cancelSignal.subscribe(taskID)
		interrupted := d.checkTaskCancellation(ctx, taskID, taskLog)
		unsubscribe()
		if interrupted {
			cancel()
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-ticker.C:
		}
	}
}

func (d *Daemon) checkTaskCancellation(ctx context.Context, taskID string, taskLog *slog.Logger) bool {
	status, err := d.client.GetTaskStatus(ctx, taskID)
	if !shouldInterruptTask(status, err) {
		return false
	}
	if err != nil {
		taskLog.Info("task gone server-side, interrupting agent", "error", err)
	} else {
		taskLog.Info("task reached terminal state server-side, interrupting agent", "status", status.Status)
	}
	return true
}

// shouldInterruptTask decides whether a status poll means the agent must stop.
// Transient network/5xx errors deliberately do not kill a healthy run.
func shouldInterruptTask(status *protocol.TaskStatusResponse, err error) bool {
	if err != nil {
		return isTaskNotFoundError(err)
	}
	if status == nil {
		return false
	}
	if status.CancelRequested {
		return true
	}
	switch status.Status {
	case "completed", "failed", "cancelled":
		return true
	default:
		return false
	}
}

// executeTaskAttempt is one backend.Execute call for the task with a fixed
// session path. Extracted so the session-degrade retry (design 12-03 §4.2)
// changes only the SessionPath argument between attempts. images are the
// multimodal attachments writeContextFiles just materialised and validated;
// the retry reuses them unchanged (the files did not move).
func (d *Daemon) executeTaskAttempt(
	runCtx context.Context,
	task protocol.ClaimedTask,
	workDir, sessionPath string,
	promptFiles []string,
	mcpExtPath, issueToolPath string,
	taskEnv []string,
	images []agent.ImageContent,
) (*agent.Session, error) {
	return d.backend.Execute(runCtx, task.Prompt, agent.ExecOptions{
		Cwd:                 workDir,
		Model:               task.Model,
		ThinkingLevel:       task.ThinkingLevel,
		SessionPath:         sessionPath,
		Timeout:             d.cfg.AgentTimeout,
		Images:              images,
		AppendSystemPrompts: promptFiles,
		Skills:              task.AgentSkills,
		Env:                 taskEnv,
		MCPExtensionPath:    mcpExtPath,
		ExtensionPaths:      extensionPaths(issueToolPath),
		InheritPiMCP:        task.AgentMCPInheritPi,
		InheritPiExtensions: task.AgentExtensionsInheritPi,
		ExecutablePath:      d.cfg.PiExecutable,
		// The backend calls this on its stdout reader goroutine, so the HTTP
		// report lives in its own goroutine: nothing on that reader may block.
		OnContextUsage: func(usage agent.ContextUsage) {
			go d.reportContextUsage(runCtx, task, usage)
		},
		Logger: d.logger.With("task_id", task.ID, "runtime_id", task.RuntimeID),
	})
}

// reportContextUsage forwards one context-window sample to the server
// (12-13-context-usage-ring). Deliberately best-effort: the sample only updates
// a UI gauge, so an older server (404 on the route) or a transient failure is
// logged at debug level and dropped — no retry, no outbox, no effect on the
// run's terminal verdict. WithoutCancel keeps the report usable after the run
// context is cancelled (the sample of a cancelled run is still the truth).
func (d *Daemon) reportContextUsage(runCtx context.Context, task protocol.ClaimedTask, usage agent.ContextUsage) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(runCtx), messageHTTPTimeout)
	defer cancel()
	err := d.client.ReportTaskContextUsage(ctx, task.ID, protocol.ReportTaskContextUsageRequest{
		Tokens:        usage.Tokens,
		ContextWindow: usage.Window,
	})
	if err != nil {
		d.logger.Debug("report context usage failed", "task_id", task.ID, "error", err)
	}
}

// issueDegradeSessionPath renders the fresh session file an issue run falls
// back to when resuming IssueSessionPath failed: one per (issue, agent,
// task), so a retried run never collides with the file it just abandoned.
func issueDegradeSessionPath(home string, task protocol.ClaimedTask) string {
	name := "issue-" + task.IssueID + "-" + task.AgentID + "-" + task.ID + ".jsonl"
	return filepath.Join(home, ".nontica", "pi-sessions", name)
}

// finishTask converts an agent result into the matching terminal report.
// sessionFile is the base name of the pi session file the run actually used
// (after any issue-session degrade); the server writes it back into
// issue.session_ref so failed / cancelled runs stay resumable.
//
// daemonShutdown reports whether the daemon's own context was cancelled while
// the run was in flight. Such a run is not the agent's failure: unless the
// server explicitly asked for cancellation, it is reported as a retryable
// runtime_recovery failure so the task is not lost to a SIGTERM.
func (d *Daemon) finishTask(ctx context.Context, taskID, workDir, sessionFile string, result agent.Result, daemonShutdown bool, taskLog *slog.Logger) {
	usage := usageEntries(result.Usage)

	cancelRequested := false
	if daemonShutdown || result.Status == agent.StatusAborted || result.Status == agent.StatusFailed {
		cancelRequested = d.serverCancelRequested(ctx, taskID)
	}
	if daemonShutdown && !cancelRequested && result.Status != agent.StatusCompleted {
		taskLog.Warn("daemon shutting down mid-task; reporting a retryable failure")
		d.reportTerminal(ctx, terminalReportKindFail, taskID, protocol.TaskFailRequest{
			Error:         "execution cancelled: daemon shutdown",
			FailureReason: "runtime_recovery",
			SessionID:     result.SessionID,
			WorkDir:       workDir,
			Usage:         usage,
		})
		return
	}

	switch result.Status {
	case agent.StatusCompleted:
		d.reportTerminal(ctx, terminalReportKindComplete, taskID, protocol.TaskCompleteRequest{
			Output:      result.Output,
			SessionID:   result.SessionID,
			SessionFile: sessionFile,
			WorkDir:     workDir,
			Usage:       usage,
		})

	case agent.StatusAborted:
		if cancelRequested {
			d.reportTerminal(ctx, terminalReportKindCancelAck, taskID, protocol.TaskCancelAckRequest{
				Output:      result.Output,
				SessionID:   result.SessionID,
				SessionFile: sessionFile,
				WorkDir:     workDir,
			})
			return
		}
		taskLog.Info("agent aborted without a server cancellation request")
		d.reportTerminal(ctx, terminalReportKindFail, taskID, protocol.TaskFailRequest{
			Error:         "execution cancelled",
			FailureReason: "agent_error",
			SessionID:     result.SessionID,
			SessionFile:   sessionFile,
			WorkDir:       workDir,
			Usage:         usage,
		})

	default:
		// A failed run for a task the user cancelled is a cancellation, not a
		// failure. Reporting it as one would queue a retry for a task nobody
		// wants anymore.
		if result.Status == agent.StatusFailed && cancelRequested {
			d.reportTerminal(ctx, terminalReportKindCancelAck, taskID, protocol.TaskCancelAckRequest{
				Output:      result.Output,
				SessionID:   result.SessionID,
				SessionFile: sessionFile,
				WorkDir:     workDir,
			})
			return
		}
		failureReason := result.FailureReason
		if failureReason == "" {
			switch result.Status {
			case agent.StatusTimeout:
				failureReason = "timeout"
			case agent.StatusCleanupUnconfirmed:
				failureReason = "cleanup_unconfirmed"
			default:
				failureReason = "agent_error"
			}
		}
		errorText := result.Error
		if errorText == "" {
			errorText = string(result.Status)
		}
		d.reportTerminal(ctx, terminalReportKindFail, taskID, protocol.TaskFailRequest{
			Error:         errorText,
			FailureReason: failureReason,
			SessionID:     result.SessionID,
			SessionFile:   sessionFile,
			WorkDir:       workDir,
			Usage:         usage,
		})
	}
}

// reportTerminal persists a terminal report, tries once immediately, and
// leaves it for the replay loop on failure.
func (d *Daemon) reportTerminal(ctx context.Context, kind, taskID string, payload any) {
	if d.reports == nil {
		return
	}
	record, err := d.reports.enqueue(kind, taskID, payload)
	if err != nil {
		d.logger.Error("enqueue terminal report failed", "task_id", taskID, "kind", kind, "error", err)
		return
	}

	deliverCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := d.deliverTerminalReport(deliverCtx, record); err != nil {
		d.logger.Warn("terminal report delivery failed; queued for replay",
			"task_id", taskID, "kind", kind, "error", err)
		d.reports.signalReplay()
		return
	}
	if err := d.reports.acknowledge(record, record.Payload); err != nil {
		d.logger.Warn("remove delivered terminal report failed", "task_id", taskID, "error", err)
	}
}

// deliverTerminalReport sends one queued record. It is also the replay loop's
// delivery function.
func (d *Daemon) deliverTerminalReport(ctx context.Context, record terminalReportRecord) error {
	switch record.Kind {
	case terminalReportKindComplete:
		var req protocol.TaskCompleteRequest
		if err := json.Unmarshal(record.Payload, &req); err != nil {
			return permanentPayloadError(record, err)
		}
		return d.client.CompleteTask(ctx, record.TaskID, req)

	case terminalReportKindFail:
		var req protocol.TaskFailRequest
		if err := json.Unmarshal(record.Payload, &req); err != nil {
			return permanentPayloadError(record, err)
		}
		return d.client.FailTask(ctx, record.TaskID, req)

	case terminalReportKindCancelAck:
		var req protocol.TaskCancelAckRequest
		if err := json.Unmarshal(record.Payload, &req); err != nil {
			return permanentPayloadError(record, err)
		}
		return d.client.AckCancelled(ctx, record.TaskID, req)

	default:
		return fmt.Errorf("unsupported terminal report kind %q", record.Kind)
	}
}

// permanentPayloadError marks an undecodable local payload as permanently
// rejected so the outbox can quarantine it instead of replaying forever.
func permanentPayloadError(record terminalReportRecord, err error) error {
	return &requestError{
		Method:     "local",
		Path:       record.Kind + "/" + record.TaskID,
		StatusCode: http.StatusBadRequest,
		Body:       "invalid queued payload: " + err.Error(),
	}
}

func usageEntries(usage map[string]agent.TokenUsage) []protocol.TaskUsageEntry {
	if len(usage) == 0 {
		return nil
	}
	models := make([]string, 0, len(usage))
	for model := range usage {
		models = append(models, model)
	}
	sort.Strings(models)
	out := make([]protocol.TaskUsageEntry, 0, len(models))
	for _, model := range models {
		u := usage[model]
		out = append(out, protocol.TaskUsageEntry{
			Model:      model,
			Input:      u.Input,
			Output:     u.Output,
			CacheRead:  u.CacheRead,
			CacheWrite: u.CacheWrite,
		})
	}
	return out
}

func classifyExecuteFailure(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	text := strings.ToLower(err.Error())
	switch {
	case strings.Contains(text, "network"), strings.Contains(text, "connection"),
		strings.Contains(text, "econnreset"), strings.Contains(text, "timed out"):
		return "provider_network"
	case strings.Contains(text, "401"), strings.Contains(text, "403"),
		strings.Contains(text, "api key"), strings.Contains(text, "authentication"):
		return "provider_auth"
	case strings.Contains(text, "429"), strings.Contains(text, "rate limit"), strings.Contains(text, "quota"):
		return "provider_quota"
	default:
		return "agent_error"
	}
}

// waitForTaskCleanup waits for the in-flight task set and, when the grace
// expires, force-kills the process groups those tasks registered. Without this
// a wedged pi leaves the daemon stuck and the tasks undispatched after restart.
func (d *Daemon) waitForTaskCleanup(timeout time.Duration) {
	done := make(chan struct{})
	go func() {
		d.taskWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(timeout):
		slog.Error("in-flight tasks did not finish before shutdown timeout; killing their process groups",
			"timeout", timeout.String())
		d.killTrackedProcesses()
	}
}

func signalPollerWakeup(wakeup chan<- struct{}) {
	select {
	case wakeup <- struct{}{}:
	default:
	}
}

func drainAvailableSlots(sem chan int, max int) []int {
	if max <= 0 {
		return nil
	}
	slots := make([]int, 0, max)
	for len(slots) < max {
		select {
		case slot := <-sem:
			slots = append(slots, slot)
		default:
			return slots
		}
	}
	return slots
}

func waitForTaskSlot(ctx context.Context, sem chan int, wakeup <-chan struct{}, wait time.Duration) (slot int, acquired, woke bool, err error) {
	select {
	case slot = <-sem:
		return slot, true, false, nil
	case <-ctx.Done():
		return 0, false, false, ctx.Err()
	default:
	}
	if wait <= 0 {
		return 0, false, false, nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case slot = <-sem:
		return slot, true, false, nil
	case <-wakeup:
		return 0, false, true, nil
	case <-ctx.Done():
		return 0, false, false, ctx.Err()
	case <-timer.C:
		return 0, false, false, nil
	}
}

func newTaskSlotSemaphore(maxConcurrent int) chan int {
	if maxConcurrent <= 0 {
		maxConcurrent = 1
	}
	sem := make(chan int, maxConcurrent)
	for i := 0; i < maxConcurrent; i++ {
		sem <- i
	}
	return sem
}

func sleepWithContextOrWakeup(ctx context.Context, d time.Duration, wakeups <-chan struct{}) error {
	if wakeups == nil {
		return sleepWithContext(ctx, d)
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-wakeups:
		return nil
	case <-timer.C:
		return nil
	}
}

// sessionPathFor picks the pi session file a task resumes. An issue run
// resumes the file the server recorded in issue.session_ref (file NAME only,
// relative to ~/.nontica/pi-sessions — the daemon decides names, the server
// stores facts). A conversation turn resumes the conversation's own file so
// every later turn sees the earlier ones (D8); anything else gets a per-task
// file. The server's one-active-task-per-conversation guard is what makes
// the shared file safe: tryLockPiSessionFile would otherwise reject a second
// open.
func sessionPathFor(home string, task protocol.ClaimedTask) string {
	if task.IssueSessionPath != "" {
		return filepath.Join(home, ".nontica", "pi-sessions", task.IssueSessionPath)
	}
	name := task.ID + ".jsonl"
	if task.ConversationID != "" {
		name = "conversation-" + task.ConversationID + ".jsonl"
	}
	return filepath.Join(home, ".nontica", "pi-sessions", name)
}

// extensionPaths lists the extra -e modules for a run; empty entries are
// dropped so an absent issue-tools file yields no flag.
func extensionPaths(paths ...string) []string {
	var out []string
	for _, p := range paths {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
