package serve

// Starting an instance (/start): choosing a port, launching Chrome, checking the GPU, granting the lease.

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"time"

	"github.com/bugstan/wingrid/internal/api"
	"github.com/bugstan/wingrid/internal/chromeproc"
	"github.com/bugstan/wingrid/internal/config"
	"github.com/bugstan/wingrid/internal/i18n"
	"github.com/bugstan/wingrid/internal/instance"
	"github.com/bugstan/wingrid/internal/lease"
	"github.com/bugstan/wingrid/internal/state"
	"github.com/bugstan/wingrid/internal/winmgr"
)

// listening reports whether something listens on the local port.
func listening(port int) bool {
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 300*time.Millisecond)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// canBind binds the local port and releases it at once. It is false when another program holds the port, including ports that
// nobody listens on but that are reserved by the system or bound exclusively (such as one just released by WSL mirrored networking).
func canBind(port int) bool {
	l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return false
	}
	l.Close()
	return true
}

// freePorts returns the free ports of the pool (instance.FreePorts): the pool is as large as the total number of slots, taken consecutively from PortMin.
// Ports of our own instances and those in busy count toward the pool (busy holds orphans being closed, whose process may have just exited
// before the cleanup finished, requests that have a port but are not registered yet, and starting ports).
// Ports that something else listens on or that cannot be bound are skipped, and the pool extends past them.
func freePorts(snap *winmgr.Snapshot, busy map[int]bool) []int {
	return instance.FreePorts(len(snap.AllSlots),
		func(p int) bool { return busy[p] || snap.InstanceByPort(p) != nil },
		func(p int) bool { return listening(p) || !canBind(p) })
}

// startFailed is a failed instance start (503 start_failed).
func startFailed(format string, a ...any) error {
	return api.Fail(http.StatusServiceUnavailable, api.CodeStartFailed, format, a...)
}

// startInstanceMode starts an instance: allocate a port and a slot (queued), launch Chrome without activating it, set WS_EX_NOACTIVATE as soon as
// the window appears and place it in the slot, open the CDP proxy, register, record the version, check the GPU (software rendering closes the
// instance and reports an error) and clean up. With lease in the request the service lease is registered last. Chrome starts one at a time.
// ctx is the request context. Canceled while queued: leave the queue (a group request fails as a whole); started but not registered:
// closeUnregistered; registered: abortStarted. None of the three grants a lease.
// A failed start terminates the process and waits for its exit (a registered one is unregistered first, see abortStarted). A process whose exit
// is not confirmed is closed as an orphan by the periodic check once the start has returned (see isOrphan).
func (s *server) startInstanceMode(ctx context.Context, r api.StartReq) (*api.StartResp, error) {
	wait, need, err := validStart(r)
	if err != nil {
		return nil, err
	}
	// Queued requests count as starting too: a quit without force is refused
	if err := s.lifecycle.beginStart(); err != nil {
		return nil, err
	}
	defer s.lifecycle.endStart()
	owner := r.Owner
	if owner == "" {
		owner = r.Caller
	}
	label := owner
	if label == "" {
		label = i18n.T("instance", "实例")
	}
	// Allocate slot and port in FIFO order (a complete group is placed on one monitor, see allocq.go); the start lock is not held, so queuing does not block other starts
	slot, port, release, err := s.allocWait(ctx, r, need, label, wait)
	if err != nil {
		return nil, err
	}
	defer release() // the instance is registered (its registration holds the slot from then on) or the start failed
	// Starting lasts from getting the port until the return: the periodic check does not close it as an orphan, reap skips it, the port is not allocated again
	s.mu.Lock()
	s.starting[port] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.starting, port)
		s.mu.Unlock()
	}()
	for !s.startMu.TryLock() {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-s.quit:
			return nil, api.Fail(http.StatusServiceUnavailable, api.CodeServeQuitting, "%s", i18n.T("serve is quitting", "serve 正在退出"))
		case <-time.After(100 * time.Millisecond):
		}
	}
	defer s.startMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if owner == "" {
		owner = fmt.Sprintf(i18n.T("port %d", "端口 %d"), port)
	}

	name, _ := instance.UserDirName(port)
	dir := filepath.Join(config.Dir(), "profiles", name)
	title := state.WindowTitle(r.Owner, port)
	opt := chromeproc.LaunchOptions{UserDataDir: dir, WindowName: title, Bounds: slot.Rect}
	fg := winmgr.MarkForeground()
	proc, err := chromeproc.Launch(opt)
	if err != nil {
		return nil, startFailed(i18n.T("failed to launch Chrome: %v", "启动 Chrome 失败：%v"), err)
	}
	// Failure before registration: terminate and wait for the exit; if it is not confirmed, the periodic check closes the process as an orphan after the start returns.
	closeUnregistered := func(cause error, link *proxyLink) (*api.StartResp, error) {
		if link != nil {
			link.Close()
		}
		terminateErr := proc.Terminate(1)
		exited, _ := proc.Wait(5 * time.Second)
		proc.Close()
		if !exited {
			s.logf("port %d (PID %d): start failed, exit not confirmed after termination (%v), left to the periodic check as an orphan", port, proc.PID, terminateErr)
			return nil, fmt.Errorf(i18n.T("%w; exit of PID %d not confirmed, it will be closed as an orphan", "%w；PID %d 退出未确认，稍后按孤儿关闭"), cause, proc.PID)
		}
		return nil, cause
	}
	s.logf("port %d: launched Chrome (PID %d, profile directory %s)", port, proc.PID, name)
	var hwnd uintptr
	for end := time.Now().Add(30 * time.Second); hwnd == 0 && time.Now().Before(end); {
		if err := ctx.Err(); err != nil {
			return closeUnregistered(err, nil)
		}
		if hwnd = winmgr.FindMainWindow(proc.PID); hwnd == 0 {
			time.Sleep(50 * time.Millisecond)
		}
	}
	if hwnd == 0 {
		return closeUnregistered(startFailed(i18n.T("the Chrome window on port %d did not appear within 30 seconds", "端口 %d 的 Chrome 窗口 30 秒内没有出现"), port), nil)
	}
	// Explorer assigns the taskbar button by the monitor the window intersects when it is shown (the primary one if none) and moves it only when the
	// nearest monitor changes. ToDIP makes Chrome create the window on the slot's monitor; should its coordinate conversion differ and the window
	// appear elsewhere, PlaceWindow registers the button again after placing.
	winmgr.SetNoActivate(hwnd, true)
	fr, br := winmgr.PlaceWindow(hwnd, slot.Rect)
	if br != nil {
		s.logf("port %d placed in slot %d: Chrome %s", port, slot.No, br)
	}
	winmgr.RaiseNoActivate(hwnd)
	fgKept := winmgr.RestoreForeground(fg, []uint32{proc.PID})
	link, err := s.openLink(port, proc)
	if err != nil {
		return closeUnregistered(startFailed("%v", err), nil)
	}
	hwnd = winmgr.Attach(proc.PID, hwnd, link.p.Session()) // from here on the window can also be moved on macOS
	// Check the slot and register under layoutMu: if a monitor change caused a relayout after the allocation, place by the applied layout instead
	// (registerSlot, without breaking the refresh rate or same-monitor constraints); a relayout after the registration moves the instance by its registration
	s.layoutMu.Lock()
	if snap, err := s.snapshot(); err == nil {
		if sl, moved := registerSlot(slot, s.appliedSlots, snap.Slots, snap.Mons, need); moved {
			fg := winmgr.MarkForeground()
			fr, br = winmgr.PlaceWindow(hwnd, sl.Rect)
			fgKept = winmgr.RestoreForeground(fg, []uint32{proc.PID}) && fgKept
			s.logf("port %d: relayout after a monitor change since the allocation, slot %d is now on %s, moving there", port, sl.No, sl.Device)
			if br != nil {
				s.logf("port %d moved to slot %d: Chrome %s", port, sl.No, br)
			}
			slot = sl
		}
	}
	now := nowMS()
	in := &state.Inst{
		Port: port, PID: proc.PID, Created: proc.Created, HWND: winmgr.HwndStr(hwnd), Slot: slot.No, Placed: &fr,
		Owner: owner, Label: r.Owner,
		StartedAt: now, Mode: "pipe",
	}
	if r.Lease != nil {
		in.LeaseMode, in.IdleCleanup = "service", r.Lease.IdleCleanup
	}
	in.AddEvent(state.Event{T: now, Kind: "place", Rect: &fr})
	_ = s.store.Update(func(st *state.State) bool { st.Put(in); return true })
	live := &liveInst{port: port, pid: proc.PID, created: proc.Created, proc: proc, link: link}
	s.addLive(live)
	s.tracker.Set(port, winmgr.Tracked{PID: proc.PID, HWND: hwnd, Slot: slot.No, Placed: &fr})
	s.layoutMu.Unlock()

	resp := &api.StartResp{Port: port, Slot: slot.No, PID: proc.PID, Created: proc.Created, Token: link.p.Token(), CDPURL: fmt.Sprintf("http://127.0.0.1:%d/%s", port, link.p.Token()),
		WindowName: title}
	if !fgKept {
		resp.Messages = append(resp.Messages, i18n.T("the Chrome instance took the foreground during the start and it could not be restored", "启动期间 Chrome 实例抢到前台，未能还原"))
	}
	if v, err := link.Version(); err == nil {
		resp.Version = v
		var changed bool
		var msg string
		_ = s.store.Update(func(st *state.State) bool {
			changed, msg = state.VersionChange(st.LastVersion, v)
			if x := st.Get(port); x != nil {
				x.Version = v
			}
			st.LastVersion = v
			return true
		})
		if changed {
			resp.Messages = append(resp.Messages, msg)
			s.notify(state.NoticeVersion(msg))
		}
	} else {
		resp.Messages = append(resp.Messages, i18n.T("failed to get the Chrome version: ", "取 Chrome 版本失败：")+err.Error())
	}
	ok, dev, detail, err := link.GPUCheck()
	switch {
	case err != nil:
		resp.Messages = append(resp.Messages, i18n.T("GPU check failed: ", "GPU 检查失败：")+err.Error())
	case !ok:
		s.notify(state.NoticeGPU(port, detail))
		return nil, s.abortStarted(live, startFailed(i18n.T("port %d does not use the GPU (%s)", "端口 %d 没有用上 GPU（%s）"), port, detail))
	}
	resp.GPUDevice = dev
	if n, err := link.Clean(!r.KeepState); err != nil {
		if r.KeepState {
			resp.Messages = append(resp.Messages, i18n.T("failed to navigate the initial page to a blank page (the instance is usable): ", "初始页导航到空白页失败（实例照常可用）：")+err.Error())
		} else {
			resp.Messages = append(resp.Messages, i18n.T("failed to clear the site data of cleanOrigins (the instance is usable): ", "清理 cleanOrigins 的站点数据失败（实例照常可用）：")+err.Error())
		}
	} else if !r.KeepState {
		resp.ClosedTabs, resp.Cleaned = n, true
	}
	if snap, err := s.snapshot(); err == nil {
		resp.Display = displayOfSlot(snap, slot.No)
	}
	if err := ctx.Err(); err != nil {
		return nil, s.abortStarted(live, err)
	}
	if r.Lease != nil {
		// Register the lease under the same lock as leaseExit: write the lease ID only after confirming that the instance is still managed (not exited, not unregistered)
		s.mu.Lock()
		registered := s.live[port] == live
		var g lease.Ident
		if registered {
			g = s.leases.Grant(port, proc.PID, proc.Created, link.p.Token())
			live.leaseID = g.ID
		}
		s.mu.Unlock()
		if !registered {
			return nil, startFailed(i18n.T("the instance on port %d (PID %d) exited before its lease was registered", "端口 %d（PID %d）的实例在租约登记前退出"), port, proc.PID)
		}
		resp.Lease = &api.LeaseGrant{ID: g.ID, TTLMs: lease.TTL.Milliseconds()}
		if err := ctx.Err(); err != nil {
			// The caller disconnected after the registration, so the response cannot arrive: close at once. Other lost responses are covered by the 60-second expiry
			s.leases.Close(g.ID, "caller disconnected", lease.DefaultTimeout)
			return nil, err
		}
	}
	s.logf("port %d ready: slot %d, %s, GPU %s", port, slot.No, resp.Version, dev)
	return resp, nil
}

// abortStarted cleans up an instance whose start failed after registration: first unregister it (live record, state, window tracking; no
// "exited unexpectedly" notification and no lease exit receipt, because the caller never got the lease), then terminate it and wait for the exit.
// A process whose exit is not confirmed is no longer managed, nor starting once the start returns, so the periodic check closes it as an orphan (see isOrphan).
func (s *server) abortStarted(l *liveInst, cause error) error {
	s.mu.Lock()
	l.expected, l.stopping = true, true
	if s.live[l.port] == l {
		delete(s.live, l.port)
	}
	s.mu.Unlock()
	s.tracker.RemoveIf(l.port, l.pid)
	s.forgetGone(l.port, &state.ReapPick{Port: l.port, PID: l.pid, Created: l.created})
	if l.link != nil {
		l.link.Close()
	}
	// Terminate and wait through our own handle: the exited goroutine closes l.proc after the process exits
	proc, gone, err := openForClose(l.pid)
	switch {
	case gone:
		return fmt.Errorf(i18n.T("%w (the instance has ended)", "%w（实例已结束）"), cause)
	case err != nil:
		s.logf("port %d (PID %d): start failed and the process could not be opened (%v), left to the periodic check as an orphan", l.port, l.pid, err)
		return fmt.Errorf(i18n.T("%w; exit of PID %d not confirmed, it will be closed as an orphan", "%w；PID %d 退出未确认，稍后按孤儿关闭"), cause, l.pid)
	}
	defer proc.Close()
	if proc.Created != l.created {
		return fmt.Errorf(i18n.T("%w (the instance has ended)", "%w（实例已结束）"), cause) // the PID was reused: the original process exited long ago
	}
	terminateErr := proc.Terminate(1)
	if exited, _ := proc.Wait(5 * time.Second); !exited {
		s.logf("port %d (PID %d): start failed, exit not confirmed after termination (%v), left to the periodic check as an orphan", l.port, l.pid, terminateErr)
		return fmt.Errorf(i18n.T("%w; exit of PID %d not confirmed, it will be closed as an orphan", "%w；PID %d 退出未确认，稍后按孤儿关闭"), cause, l.pid)
	}
	s.logf("port %d (PID %d): start failed, terminated", l.port, l.pid)
	return fmt.Errorf(i18n.T("%w (the instance was terminated)", "%w（实例已强制结束）"), cause)
}

// openLink connects through the CDP pipe of Chrome and opens the proxy.
func (s *server) openLink(port int, proc *chromeproc.Process) (*proxyLink, error) {
	return openPipeLink(port, proc, s.logf, func(kind, action string) { s.proxyNote(port, kind, action) })
}
