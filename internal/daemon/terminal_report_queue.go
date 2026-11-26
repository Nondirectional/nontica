// Durable outbox for terminal task reports (complete / fail / cancel-ack).
//
// Adapted from Multica (https://github.com/multica-ai/multica),
// internal/daemon/terminal_report_queue.go,
// Copyright Index Labs (Hong Kong) Limited.
package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	terminalReportRecordVersion = 1
	terminalReportReplayWorkers = 4

	terminalReportReplayInitialBackoff = 5 * time.Second
	terminalReportReplayMaxBackoff     = 5 * time.Minute

	// An unchanged payload must collect three explicit permanent rejections
	// over at least ten minutes before it is quarantined. The count rejects a
	// one-off proxy response; the age keeps startup/reconnect nudges from
	// turning three rapid attempts into a false permanent verdict.
	terminalReportPermanentRejectionLimit = 3
	terminalReportPermanentRejectionAge   = 10 * time.Minute
)

// Terminal report kinds.
const (
	terminalReportKindComplete  = "complete"
	terminalReportKindFail      = "fail"
	terminalReportKindCancelAck = "cancel_ack"
)

// terminalReportRecord is the on-disk form of one terminal callback. It
// deliberately contains no auth token: replay always uses the daemon's current
// credential.
type terminalReportRecord struct {
	Version int             `json:"version"`
	Kind    string          `json:"kind"`
	TaskID  string          `json:"task_id"`
	Payload json.RawMessage `json:"payload"`

	PermanentRejectionCount   int        `json:"permanent_rejection_count,omitempty"`
	FirstPermanentRejectionAt *time.Time `json:"first_permanent_rejection_at,omitempty"`
	QuarantinedAt             *time.Time `json:"quarantined_at,omitempty"`
}

// terminalReportStore is a file-backed outbox. One file per task keeps each
// acknowledgement independent, and hashing task IDs prevents a malformed task
// ID from becoming a path traversal primitive.
type terminalReportStore struct {
	dir    string
	wakeup chan struct{}
	logger *slog.Logger

	mu  sync.Mutex
	now func() time.Time
}

// newTerminalReportStore creates the outbox for one (server, daemon) identity.
func newTerminalReportStore(cfg Config, daemonID string, logger *slog.Logger) *terminalReportStore {
	if logger == nil {
		logger = slog.Default()
	}
	identity := strings.TrimRight(cfg.ServerURL, "/") + "\x00" + daemonID
	sum := sha256.Sum256([]byte(identity))
	namespace := hex.EncodeToString(sum[:16])
	root := filepath.Join(cfg.WorkspacesRoot, ".pending-terminal-reports", "v1")
	return &terminalReportStore{
		dir:    filepath.Join(root, namespace),
		wakeup: make(chan struct{}, 1),
		logger: logger,
		now:    time.Now,
	}
}

func (s *terminalReportStore) failedDir() string { return filepath.Join(s.dir, "failed") }

func terminalReportFileName(taskID string) string {
	sum := sha256.Sum256([]byte(taskID))
	return hex.EncodeToString(sum[:]) + ".json"
}

func validTerminalReportKind(kind string) bool {
	switch kind {
	case terminalReportKindComplete, terminalReportKindFail, terminalReportKindCancelAck:
		return true
	default:
		return false
	}
}

func (s *terminalReportStore) ensureDir(dir string) error {
	if dir == "" {
		return errors.New("terminal report store is not configured")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create terminal report queue: %w", err)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("inspect terminal report queue: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("terminal report queue is not a real directory: %s", dir)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("secure terminal report queue: %w", err)
	}
	return nil
}

// enqueue persists one terminal report before it is sent. Re-enqueuing the
// same unchanged record is a no-op; a conflicting payload is an error.
func (s *terminalReportStore) enqueue(kind, taskID string, payload any) (terminalReportRecord, error) {
	if strings.TrimSpace(taskID) == "" {
		return terminalReportRecord{}, errors.New("terminal report has no task id")
	}
	if !validTerminalReportKind(kind) {
		return terminalReportRecord{}, fmt.Errorf("unsupported terminal report kind %q", kind)
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return terminalReportRecord{}, fmt.Errorf("encode terminal report payload: %w", err)
	}
	record := terminalReportRecord{
		Version: terminalReportRecordVersion,
		Kind:    kind,
		TaskID:  taskID,
		Payload: body,
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureDir(s.dir); err != nil {
		return terminalReportRecord{}, err
	}
	name := terminalReportFileName(taskID)
	path := filepath.Join(s.dir, name)
	if existingBody, readErr := os.ReadFile(path); readErr == nil {
		existing, decodeErr := decodeTerminalReportRecord(existingBody)
		if decodeErr != nil {
			return terminalReportRecord{}, fmt.Errorf("existing terminal report %s is unreadable: %w", name, decodeErr)
		}
		if !terminalReportRecordsEqual(existing, record) {
			return terminalReportRecord{}, fmt.Errorf("terminal report for task %s conflicts with the pending payload", taskID)
		}
		return existing, nil
	} else if !errors.Is(readErr, os.ErrNotExist) {
		return terminalReportRecord{}, fmt.Errorf("read existing terminal report %s: %w", name, readErr)
	}
	if err := writeTerminalReportRecord(s.dir, name, record); err != nil {
		return terminalReportRecord{}, err
	}
	return record, nil
}

// writeTerminalReportRecord publishes a fully-flushed record with an atomic
// rename.
func writeTerminalReportRecord(dir, name string, record terminalReportRecord) error {
	body, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("encode terminal report: %w", err)
	}
	body = append(body, '\n')

	tmp, err := os.CreateTemp(dir, "."+strings.TrimSuffix(name, ".json")+"-*.tmp")
	if err != nil {
		return fmt.Errorf("create terminal report temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("secure terminal report temp file: %w", err)
	}
	if _, err := tmp.Write(body); err != nil {
		cleanup()
		return fmt.Errorf("write terminal report temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("sync terminal report temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("close terminal report temp file: %w", err)
	}
	if err := os.Rename(tmpPath, filepath.Join(dir, name)); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("publish terminal report: %w", err)
	}
	if err := syncDir(dir); err != nil {
		return fmt.Errorf("sync terminal report queue: %w", err)
	}
	return nil
}

func decodeTerminalReportRecord(body []byte) (terminalReportRecord, error) {
	var record terminalReportRecord
	if err := json.Unmarshal(body, &record); err != nil {
		return terminalReportRecord{}, err
	}
	return record, nil
}

func terminalReportRecordsEqual(a, b terminalReportRecord) bool {
	return a.Version == b.Version &&
		a.Kind == b.Kind &&
		a.TaskID == b.TaskID &&
		bytes.Equal(a.Payload, b.Payload)
}

// pending lists every queued report, sorted for deterministic replay order.
func (s *terminalReportStore) pending() ([]terminalReportRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureDir(s.dir); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, fmt.Errorf("read terminal report queue: %w", err)
	}
	items := make([]terminalReportRecord, 0, len(entries))
	var errs []error
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		body, readErr := os.ReadFile(filepath.Join(s.dir, entry.Name()))
		if readErr != nil {
			errs = append(errs, fmt.Errorf("read %s: %w", entry.Name(), readErr))
			continue
		}
		record, decodeErr := decodeTerminalReportRecord(body)
		if decodeErr != nil {
			errs = append(errs, fmt.Errorf("decode %s: %w", entry.Name(), decodeErr))
			continue
		}
		if record.Version != terminalReportRecordVersion || !validTerminalReportKind(record.Kind) || record.TaskID == "" {
			errs = append(errs, fmt.Errorf("validate %s: unsupported or incomplete record", entry.Name()))
			continue
		}
		if want := terminalReportFileName(record.TaskID); entry.Name() != want {
			errs = append(errs, fmt.Errorf("terminal report %s does not match task id", entry.Name()))
			continue
		}
		items = append(items, record)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].TaskID < items[j].TaskID })
	return items, errors.Join(errs...)
}

// acknowledge removes a delivered report, but only while the on-disk record
// still matches the payload that was sent. A delivery can race with a newer
// enqueue for the same task; deleting blindly would drop the newer outcome.
func (s *terminalReportStore) acknowledge(record terminalReportRecord, sentPayload []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	path := filepath.Join(s.dir, terminalReportFileName(record.TaskID))
	body, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read acknowledged terminal report: %w", err)
	}
	current, decodeErr := decodeTerminalReportRecord(body)
	if decodeErr != nil {
		s.logger.Warn("skip terminal report acknowledgement: queued record is unreadable",
			"task_id", record.TaskID, "error", decodeErr)
		return nil
	}
	if current.TaskID != record.TaskID || !bytes.Equal(current.Payload, sentPayload) {
		s.logger.Warn("skip terminal report acknowledgement: queued payload changed",
			"task_id", record.TaskID)
		return nil
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove acknowledged terminal report: %w", err)
	}
	if err := syncDir(s.dir); err != nil {
		return fmt.Errorf("sync terminal report queue after acknowledgement: %w", err)
	}
	return nil
}

// permanentRejection classifies only responses whose semantics are stable for
// an unchanged request. A generic 404 (missing route / old server) stays
// retryable; only the explicit "task not found" body is permanent.
func permanentRejection(err error) (int, bool) {
	var reqErr *requestError
	if !errors.As(err, &reqErr) {
		return 0, false
	}
	switch reqErr.StatusCode {
	case http.StatusBadRequest, http.StatusForbidden:
		return reqErr.StatusCode, true
	case http.StatusNotFound:
		return reqErr.StatusCode, isTaskNotFoundError(err)
	default:
		// 409 (conflict) deliberately stays retryable: the server's cancel-ack
		// path is idempotent, so a conflict means state moved, not that this
		// payload can never be delivered.
		return 0, false
	}
}

// recordPermanentRejection durably counts an explicit rejection and moves the
// unchanged record to failed/ once both the count and age gates are met.
func (s *terminalReportStore) recordPermanentRejection(record terminalReportRecord, status int) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureDir(s.dir); err != nil {
		return false, err
	}
	name := terminalReportFileName(record.TaskID)
	path := filepath.Join(s.dir, name)
	body, err := os.ReadFile(path)
	if err != nil {
		return false, fmt.Errorf("read rejected terminal report: %w", err)
	}
	current, err := decodeTerminalReportRecord(body)
	if err != nil {
		return false, fmt.Errorf("decode rejected terminal report: %w", err)
	}
	if !terminalReportRecordsEqual(current, record) {
		return false, errors.New("rejected terminal report no longer matches the queued payload")
	}

	now := s.now().UTC()
	if current.FirstPermanentRejectionAt == nil {
		first := now
		current.FirstPermanentRejectionAt = &first
	}
	current.PermanentRejectionCount++
	age := now.Sub(*current.FirstPermanentRejectionAt)
	quarantine := current.PermanentRejectionCount >= terminalReportPermanentRejectionLimit &&
		age >= terminalReportPermanentRejectionAge
	if quarantine {
		quarantinedAt := now
		current.QuarantinedAt = &quarantinedAt
	}
	if err := writeTerminalReportRecord(s.dir, name, current); err != nil {
		return false, fmt.Errorf("persist terminal report rejection: %w", err)
	}
	if !quarantine {
		return false, nil
	}
	if err := s.ensureDir(s.failedDir()); err != nil {
		return false, fmt.Errorf("create failed terminal report queue: %w", err)
	}
	if err := os.Rename(path, filepath.Join(s.failedDir(), name)); err != nil {
		return false, fmt.Errorf("quarantine terminal report: %w", err)
	}
	if err := syncDir(s.failedDir()); err != nil {
		return true, fmt.Errorf("sync failed terminal report queue: %w", err)
	}
	if err := syncDir(s.dir); err != nil {
		return true, fmt.Errorf("sync pending terminal report queue: %w", err)
	}
	return true, nil
}

// signalReplay nudges the replay loop without blocking.
func (s *terminalReportStore) signalReplay() {
	if s == nil {
		return
	}
	select {
	case s.wakeup <- struct{}{}:
	default:
	}
}

// replayLoop delivers queued reports: immediately on startup, again on every
// signal, and on a 5s doubling backoff up to 5 minutes while work remains.
func (s *terminalReportStore) replayLoop(ctx context.Context, signal <-chan struct{}, deliver func(context.Context, terminalReportRecord) error) {
	backoff := terminalReportReplayInitialBackoff
	timer := time.NewTimer(0)
	defer timer.Stop()
	timerCh := timer.C

	reset := func(delay time.Duration) {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(delay)
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-signal:
			backoff = terminalReportReplayInitialBackoff
			reset(0)
		case <-timerCh:
			pending, delivered := s.replayOnce(ctx, deliver)
			if delivered > 0 {
				s.logger.Info("replayed pending terminal reports", "delivered", delivered, "remaining", pending)
			}
			if pending == 0 {
				backoff = terminalReportReplayInitialBackoff
				continue
			}
			reset(backoff)
			backoff *= 2
			if backoff > terminalReportReplayMaxBackoff {
				backoff = terminalReportReplayMaxBackoff
			}
		}
	}
}

// replayOnce makes one delivery attempt per queued report using a small fixed
// worker pool. The caller owns the outer backoff.
func (s *terminalReportStore) replayOnce(ctx context.Context, deliver func(context.Context, terminalReportRecord) error) (pending, delivered int) {
	items, err := s.pending()
	if err != nil {
		s.logger.Error("load pending terminal reports", "error", err)
	}
	if len(items) == 0 {
		if err != nil {
			// Keep reporting corrupt/unreadable records instead of alerting
			// once and silently dropping them from operational view.
			return 1, 0
		}
		return 0, 0
	}

	workers := terminalReportReplayWorkers
	if len(items) < workers {
		workers = len(items)
	}
	jobs := make(chan terminalReportRecord)
	var wg sync.WaitGroup
	var resultMu sync.Mutex
	remaining := len(items)

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for record := range jobs {
				if ctx.Err() != nil {
					continue
				}
				deliverErr := deliver(ctx, record)
				if deliverErr == nil {
					if ackErr := s.acknowledge(record, record.Payload); ackErr != nil {
						s.logger.Error("acknowledge terminal report", "task_id", record.TaskID, "error", ackErr)
					}
					resultMu.Lock()
					remaining--
					delivered++
					resultMu.Unlock()
					continue
				}
				status, permanent := permanentRejection(deliverErr)
				if permanent {
					quarantined, quarantineErr := s.recordPermanentRejection(record, status)
					if quarantineErr != nil {
						s.logger.Error("record permanent terminal report rejection",
							"task_id", record.TaskID, "kind", record.Kind, "status", status, "error", quarantineErr)
					}
					if quarantined {
						s.logger.Error("terminal report permanently rejected and quarantined",
							"task_id", record.TaskID, "kind", record.Kind, "status", status,
							"failed_queue", s.failedDir())
						resultMu.Lock()
						remaining--
						resultMu.Unlock()
						continue
					}
				}
				resultMu.Lock()
				s.logger.Warn("pending terminal report remains queued",
					"task_id", record.TaskID, "kind", record.Kind, "error", deliverErr)
				resultMu.Unlock()
			}
		}()
	}
	for _, record := range items {
		select {
		case jobs <- record:
		case <-ctx.Done():
			close(jobs)
			wg.Wait()
			resultMu.Lock()
			defer resultMu.Unlock()
			return remaining, delivered
		}
	}
	close(jobs)
	wg.Wait()
	if err != nil && remaining == 0 {
		// Keep the replay timer alive so corrupt/unreadable records continue
		// to surface instead of disappearing after a single startup warning.
		remaining = 1
	}
	return remaining, delivered
}

// flush performs one bounded replay pass during shutdown.
func (s *terminalReportStore) flush(ctx context.Context, deliver func(context.Context, terminalReportRecord) error, timeout time.Duration) {
	if s == nil {
		return
	}
	flushCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	pending, delivered := s.replayOnce(flushCtx, deliver)
	if delivered > 0 || pending > 0 {
		s.logger.Info("terminal report flush finished", "delivered", delivered, "remaining", pending)
	}
}

func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	return f.Sync()
}
