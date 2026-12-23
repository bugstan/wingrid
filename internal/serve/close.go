package serve

// Closing an instance with checks of its identity (PID and creation time).

import (
	"errors"
	"fmt"
	"time"

	"github.com/bugstan/wingrid/internal/api"
	"github.com/bugstan/wingrid/internal/chromeproc"
	"github.com/bugstan/wingrid/internal/i18n"
	"github.com/bugstan/wingrid/internal/state"
	"github.com/bugstan/wingrid/internal/winmgr"
)

// closeInstance closes an instance normally: mark the exit as expected, then ask for it over CDP or send WM_CLOSE to an old instance; only after the timeout is it terminated through the held process handle.
func (s *server) closeInstance(port int, timeout time.Duration, why string) (*api.StopResp, error) {
	return s.closeExpectedInstance(port, timeout, why, nil)
}

func (s *server) closeExpectedInstance(port int, timeout time.Duration, why string, expected *state.ReapPick) (*api.StopResp, error) {
	snap, err := s.snapshot()
	if err != nil {
		return nil, err
	}
	p := snap.InstanceByPort(port)
	if p == nil {
		s.forgetGone(port, expected)
		return &api.StopResp{Port: port, Closed: "none"}, nil
	}
	s.mu.Lock()
	l := s.live[port]
	s.mu.Unlock()
	// Hold a separate handle, so that the exited goroutine releasing the runtime handle does not break this exit confirmation.
	proc, gone, err := openForClose(p.PID)
	if gone {
		// The process exited after the snapshot and OpenProcess reports an invalid parameter: treat it as exited, not as an error.
		s.forgetGone(port, expected)
		return &api.StopResp{Port: port, Closed: "none"}, nil
	}
	if err != nil {
		return nil, fmt.Errorf(i18n.T("failed to open process %d: %w", "打开进程 %d 失败：%w"), p.PID, err)
	}
	defer proc.Close()
	if needsPortRecheck(expected, l, p.PID) {
		// Neither a reap plan nor a live record for this PID (also when the managed instance exited and another PID appeared on the port), so there is no
		// creation time to check. The handle is held, so the PID cannot be reused any more: take a new snapshot and confirm that the PID is still
		// the instance on this port, which rules out reuse of the PID between the snapshot and Open.
		snap2, err := s.snapshot()
		if err != nil {
			return nil, err
		}
		if !samePortInstance(snap2, port, p.PID) {
			return nil, api.Conflict(i18n.T("the process on port %d has changed, skipped", "端口 %d 的进程已变化，跳过"), port)
		}
	}
	if expected != nil && !expected.Matches(proc.PID, proc.Created) {
		return nil, api.Conflict(i18n.T("port %d is no longer the instance of the reap plan, skipped", "端口 %d 已不是回收计划中的实例，跳过"), port)
	}
	if l != nil && l.pid == p.PID && l.created != proc.Created {
		return nil, api.Conflict(i18n.T("the identity of the process on port %d has changed, skipped", "端口 %d 的进程身份已改变，跳过"), port)
	}
	if l != nil && l.pid == p.PID {
		s.mu.Lock()
		l.expected = true // makes exited skip the "exited unexpectedly" notification
		s.mu.Unlock()
	}
	// This function takes over the exit receipt of a leased instance: with the mark set, the exited goroutine does not write already-exited first; finishStopLease writes the real receipt once the mode is confirmed.
	var owned *liveInst
	s.mu.Lock()
	leased := l != nil && l.pid == p.PID && l.leaseID != ""
	if leased {
		l.stopping = true
	}
	s.mu.Unlock()
	if leased {
		owned = l
		defer func() {
			if owned == nil {
				return
			}
			// Close not confirmed (returning an error): clear the mark. If the process did exit, exited may have skipped the receipt, so write already-exited here.
			s.mu.Lock()
			owned.stopping = false
			s.mu.Unlock()
			if exited, _ := proc.Wait(0); exited {
				s.finishStopLease(owned, "already-exited")
			}
		}()
	}
	if l != nil && l.pid == p.PID && l.link != nil {
		// Client sessions are not revoked early. If the command fails, still wait for the exit and terminate through the handle of this instance after the timeout.
		if err := l.link.RequestClose(); err != nil {
			s.logf("port %d: failed to ask the browser to exit: %v; waiting for the exit, terminating if needed", port, err)
		}
	} else {
		// An instance without a CDP connection (adopted or orphan): send WM_CLOSE to the browser windows, as clicking the close button does
		for _, w := range snap.ChromeWindows(p.PID) {
			winmgr.PostClose(w.HWND)
		}
	}
	result := "normal"
	if exited, _ := proc.Wait(timeout); !exited {
		if err := proc.Terminate(1); err != nil {
			return nil, fmt.Errorf(i18n.T("failed to terminate PID %d: %w", "强制结束 PID %d 失败：%w"), p.PID, err)
		}
		if exited, _ := proc.Wait(5 * time.Second); !exited {
			return nil, fmt.Errorf(i18n.T("exit of PID %d still not confirmed after termination", "强制结束 PID %d 后仍未确认退出"), p.PID)
		}
		result = "forced"
	}
	s.logf("port %d (PID %d) closed: %s (%s)", port, p.PID, result, why)
	if owned != nil {
		s.finishStopLease(owned, result)
		owned = nil
	}
	for i := 0; i < 20; i++ { // wait up to 1 second for the exited goroutine to clean up
		s.mu.Lock()
		gone := s.live[port] == nil || s.live[port].pid != p.PID
		s.mu.Unlock()
		if gone {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	s.store.View(func(*state.State) {})
	return &api.StopResp{Port: port, PID: p.PID, Created: proc.Created, Closed: result, ConfirmedAt: nowMS()}, nil
}

// needsPortRecheck reports whether there is no creation time to check: no reap plan, and no live record or one whose PID differs from the snapshot instance.
func needsPortRecheck(expected *state.ReapPick, l *liveInst, pid uint32) bool {
	return expected == nil && (l == nil || l.pid != pid)
}

// forgetGone deletes the registration of an instance that is gone if it matches the reap plan (any registration if expected is nil).
func (s *server) forgetGone(port int, expected *state.ReapPick) {
	_ = s.store.Update(func(st *state.State) bool {
		if in := st.Get(port); in != nil && (expected == nil || expected.Matches(in.PID, in.Created)) {
			st.Delete(port)
			return true
		}
		return false
	})
}

// openForClose opens a process that is to be closed; if it no longer exists, gone is true and err is nil.
func openForClose(pid uint32) (proc *chromeproc.Process, gone bool, err error) {
	proc, err = chromeproc.Open(pid)
	if errors.Is(err, chromeproc.ErrGone) {
		return nil, true, nil
	}
	return proc, false, err
}

// samePortInstance reports whether the instance on this port in the snapshot still has the given PID.
func samePortInstance(snap *winmgr.Snapshot, port int, pid uint32) bool {
	q := snap.InstanceByPort(port)
	return q != nil && q.PID == pid
}
