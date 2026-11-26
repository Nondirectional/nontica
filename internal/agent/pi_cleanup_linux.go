//go:build linux

// Adapted from multica server/pkg/agent/pi_cleanup_linux.go and
// pi_cleanup_preflight_linux.go
// (https://github.com/multica-ai/multica), Copyright Index Labs (Hong Kong) Limited.
//
// Deviation from multica: this port reads the process table and process birth
// times from /proc instead of using pidfd_open/pidfd_send_signal. That keeps
// the package on the standard library. It still revalidates the recorded
// starttime before every signal, so a recycled PID is never targeted.

package agent

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

const piCanObserveRuntimeExit = true

// piProcStat is the subset of /proc/<pid>/stat this package needs.
type piProcStat struct {
	pid   int
	state byte
	ppid  int
	pgrp  int
	start uint64 // starttime in clock ticks since boot
}

// readPiProcStat parses /proc/<pid>/stat without trusting comm to be free of
// spaces or parentheses. Fields after the comm are whitespace-separated:
// index 0 is state (field 3), 1 ppid (4), 2 pgrp (5), and index 19 starttime
// (field 22).
func readPiProcStat(pid int) (piProcStat, error) {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return piProcStat{}, err
	}
	s := string(raw)
	openIdx := strings.IndexByte(s, '(')
	closeIdx := strings.LastIndexByte(s, ')')
	if openIdx < 0 || closeIdx <= openIdx || closeIdx+2 > len(s) {
		return piProcStat{}, fmt.Errorf("malformed /proc/%d/stat", pid)
	}
	fields := strings.Fields(s[closeIdx+2:])
	if len(fields) < 20 {
		return piProcStat{}, fmt.Errorf("short /proc/%d/stat", pid)
	}
	ppid, err := strconv.Atoi(fields[1])
	if err != nil {
		return piProcStat{}, fmt.Errorf("parse ppid for %d: %w", pid, err)
	}
	pgrp, err := strconv.Atoi(fields[2])
	if err != nil {
		return piProcStat{}, fmt.Errorf("parse pgrp for %d: %w", pid, err)
	}
	start, err := strconv.ParseUint(fields[19], 10, 64)
	if err != nil {
		return piProcStat{}, fmt.Errorf("parse starttime for %d: %w", pid, err)
	}
	state := byte('?')
	if len(fields[0]) > 0 {
		state = fields[0][0]
	}
	return piProcStat{pid: pid, state: state, ppid: ppid, pgrp: pgrp, start: start}, nil
}

// listPiProcessGroup returns every live process in pgid's process group.
// Permission failures for an individual process are ignored: only the
// process group itself is the ownership boundary, and an unreadable process
// cannot be distinguished from one that exited between readdir and read.
func listPiProcessGroup(pgid int) ([]piProcStat, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	var procs []piProcStat
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		info, err := readPiProcStat(pid)
		if err != nil {
			continue
		}
		if info.pgrp != pgid || info.state == 'Z' {
			continue
		}
		procs = append(procs, info)
	}
	return procs, nil
}

type piTrackedProcess struct {
	start uint64
}

type piLinuxProcessTracker struct {
	root                int
	known               map[int]piTrackedProcess
	observedDescendants bool
	toolInFlight        bool
}

func newPiProcessTracker(cmd *exec.Cmd) piProcessTracker {
	return &piLinuxProcessTracker{root: cmd.Process.Pid, known: make(map[int]piTrackedProcess)}
}

func (p *piLinuxProcessTracker) unobservedTools() bool { return !p.observedDescendants }

func (p *piLinuxProcessTracker) snapshot(toolInFlight bool) error {
	if toolInFlight != p.toolInFlight {
		p.observedDescendants = false
		p.toolInFlight = toolInFlight
	}
	procs, err := listPiProcessGroup(p.root)
	if err != nil {
		return fmt.Errorf("inspect runtime process group: %w", err)
	}
	current := make(map[int]uint64, len(procs))
	for _, info := range procs {
		current[info.pid] = info.start
	}
	// Release identities whose process exited or whose PID was reused.
	for pid, known := range p.known {
		if start, ok := current[pid]; !ok || start != known.start {
			delete(p.known, pid)
		}
	}
	for pid, start := range current {
		if prior, ok := p.known[pid]; ok {
			if prior.start != start {
				continue // never adopt a replacement PID
			}
			if toolInFlight && pid != p.root {
				p.observedDescendants = true
			}
			continue
		}
		p.known[pid] = piTrackedProcess{start: start}
		if toolInFlight && pid != p.root {
			p.observedDescendants = true
		}
	}
	return nil
}

func (p *piLinuxProcessTracker) signal(sig syscall.Signal) error {
	var result error
	for pid, proc := range p.known {
		info, err := readPiProcStat(pid)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			result = errors.Join(result, fmt.Errorf("inspect owned process %d: %w", pid, err))
			continue
		}
		if info.state == 'Z' || info.start != proc.start {
			continue
		}
		if err := syscall.Kill(pid, sig); err != nil && !errors.Is(err, syscall.ESRCH) {
			result = errors.Join(result, fmt.Errorf("signal owned process %d: %w", pid, err))
		}
	}
	return result
}

func (p *piLinuxProcessTracker) remaining() ([]int, error) {
	var remaining []int
	for pid, proc := range p.known {
		info, err := readPiProcStat(pid)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return remaining, fmt.Errorf("inspect owned process %d: %w", pid, err)
		}
		if info.start == proc.start && info.state != 'Z' {
			remaining = append(remaining, pid)
		}
	}
	return remaining, nil
}

func (p *piLinuxProcessTracker) close() {}

// piRuntimeExited reports whether the direct child has exited (including the
// unreaped-zombie window that precedes cmd.Wait).
func piRuntimeExited(cmd *exec.Cmd) bool {
	if cmd == nil || cmd.Process == nil {
		return true
	}
	info, err := readPiProcStat(cmd.Process.Pid)
	if err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	return info.state == 'Z'
}

// checkPiCleanupSupport verifies the /proc process table is readable before a
// run starts. Without it piRunCleanup cannot snapshot or verify the runtime's
// process tree, so Execute must decline rather than start a run it cannot
// clean up. This replaces multica's pidfd preflight: the MVP's group scan
// needs /proc alone.
func checkPiCleanupSupport() error {
	if _, err := readPiProcStat(os.Getpid()); err != nil {
		return fmt.Errorf("this Linux environment cannot read the /proc process table needed for safe cleanup: %w", err)
	}
	if _, err := os.ReadDir("/proc"); err != nil {
		return fmt.Errorf("this Linux environment cannot enumerate /proc for safe cleanup: %w", err)
	}
	return nil
}
