package serve

// Windows side of the allocation queue: each round reads the monitors, free slots and free ports and hands them to
// allocQueue / internal/alloc for planning; also records events for changed monitor settings.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/bugstan/wingrid/internal/alloc"
	"github.com/bugstan/wingrid/internal/api"
	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/i18n"
	"github.com/bugstan/wingrid/internal/instance"
	"github.com/bugstan/wingrid/internal/state"
	"github.com/bugstan/wingrid/internal/winmgr"
)

// allocLoop runs one planning round per second while requests are waiting, and at once for a new request or a released slot.
func (s *server) allocLoop() {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-s.quit:
			return
		case <-tick.C:
		case <-s.allocq.kick:
		}
		if !s.allocq.empty() {
			s.allocPass()
		}
	}
}

// allocMonitors collects the monitors for planning and error messages, with the yields in effect in the snapshot
// (explicitly yielded monitors plus a primary monitor that is not open).
func (s *server) allocMonitors(snap *winmgr.Snapshot) []alloc.Monitor {
	return alloc.MonitorsOf(snap.Mons, snap.AllSlots, snap.Slots, snap.Yielded)
}

// allocPass samples, plans and grants under layoutMu. A grant becomes pending at once, so later snapshots and move plans
// treat it as occupied.
func (s *server) allocPass() {
	s.layoutMu.Lock()
	defer s.layoutMu.Unlock()
	snap, err := s.snapshot()
	if err != nil {
		s.logf("allocation planning: cannot read the monitors: %v", err)
		return
	}
	mons := s.allocMonitors(snap)
	free := snap.FreeSlots(nil)
	pend := s.allocq.pendingSlots()
	busy := map[int]bool{}
	for _, p := range pend {
		busy[p] = true
	}
	s.mu.Lock()
	for p, v := range s.closing {
		if v {
			busy[p] = true
		}
	}
	for p := range s.starting {
		busy[p] = true
	}
	s.mu.Unlock()
	ports := freePorts(snap, busy)
	s.allocq.step(time.Now(),
		func(n alloc.Need) string { return alloc.Check(n, mons, instance.MaxPorts) },
		func(reqs []alloc.Req) alloc.Plan { return alloc.Schedule(reqs, free, mons, len(ports)) },
		ports)
}

func allocFailed(format string, a ...any) error {
	return api.Fail(http.StatusConflict, api.CodeAllocFailed, format, a...)
}

func slotBusy(format string, a ...any) error {
	return api.Fail(http.StatusConflict, api.CodeSlotBusy, format, a...)
}

// allocWait waits in the queue for an allocation (validStart has checked the parameters). It returns the slot, the port and
// a function that releases the pending entry (called once the instance is registered, or when the start fails).
// Waiting longer than wait gives 409 queue_timeout; a failed group request or no monitor that can satisfy the request gives
// 409 alloc_failed; canceling ctx leaves the queue (and fails the whole group).
func (s *server) allocWait(ctx context.Context, r api.StartReq, need alloc.Need, owner string, wait time.Duration) (geom.Slot, int, func(), error) {
	if r.Slot != 0 {
		// A fixed slot does not wait: only that the slot is free and the refresh rate is sufficient are checked (local management entry, no groups or leases)
		return s.allocFixed(r.Slot, need)
	}
	m, err := s.allocq.join(r.Group, owner, need, time.Now())
	if err != nil {
		return geom.Slot{}, 0, nil, allocFailed("%v", err)
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	noted := time.NewTimer(2 * time.Second)
	defer noted.Stop()
	for {
		select {
		case <-m.done:
			if m.err != nil {
				return geom.Slot{}, 0, nil, allocFailed("%v", m.err)
			}
			slot := m.slot.No
			return m.slot, m.port, func() { s.allocq.release(slot) }, nil
		case <-noted.C:
			// Not allocated after 2 seconds: notify once with the reason. Only the first member of a request (group or single) notifies.
			var reason string
			for _, v := range s.allocq.view(time.Now()) {
				if len(v.Owners) > 0 && v.Owners[0] == owner {
					reason = QueueText(v)
				}
			}
			if reason != "" {
				s.notify(state.Notice{Title: i18n.T("Instance waiting for a slot", "实例在排队"), Text: state.Truncate(reason, 250)})
			}
		case <-timer.C:
			why := i18n.T("timed out waiting for a slot", "等待格子超时")
			for _, v := range s.allocq.view(time.Now()) {
				for _, o := range v.Owners {
					if o == owner {
						why += fmt.Sprintf(i18n.T(" (%s)", "（%s）"), QueueText(v))
					}
				}
			}
			if s.allocq.leave(m, errors.New(i18n.T("timed out waiting", "等待超时")), time.Now()) {
				s.allocq.release(m.slot.No)
			}
			return geom.Slot{}, 0, nil, api.Fail(http.StatusConflict, api.CodeQueueTimeout, "%s", why)
		case <-ctx.Done():
			if s.allocq.leave(m, ctx.Err(), time.Now()) {
				s.allocq.release(m.slot.No)
			}
			return geom.Slot{}, 0, nil, ctx.Err()
		case <-s.quit:
			if s.allocq.leave(m, errors.New(i18n.T("serve is exiting", "serve 正在退出")), time.Now()) {
				s.allocq.release(m.slot.No)
			}
			return geom.Slot{}, 0, nil, api.Fail(http.StatusServiceUnavailable, api.CodeServeQuitting, "%s", i18n.T("serve is exiting", "serve 正在退出"))
		}
	}
}

// allocFixed handles /start with a fixed slot (wingrid.exe start -slot): the slot must be free and its refresh rate sufficient.
// Picking the slot and registering it as pending happen under layoutMu.
func (s *server) allocFixed(no int, need alloc.Need) (geom.Slot, int, func(), error) {
	s.layoutMu.Lock()
	defer s.layoutMu.Unlock()
	snap, err := s.snapshot()
	if err != nil {
		return geom.Slot{}, 0, nil, err
	}
	sl, err := snap.PickSlot(no, 0, nil)
	if err != nil {
		return geom.Slot{}, 0, nil, slotBusy("%v", err)
	}
	for _, m := range snap.Mons {
		if m.Device == sl.Device && !geom.MeetsHz(m.RefreshHz, need.MinHz) {
			return geom.Slot{}, 0, nil, allocFailed(i18n.T("slot %d is on %s, whose refresh rate of %s Hz is below the required %s Hz", "格子 %d 所在 %s 刷新率 %s Hz，低于要求的 %s Hz"), no, m.Ref(), hzText(m.RefreshHz), hzText(need.MinHz))
		}
	}
	s.mu.Lock()
	busy := map[int]bool{}
	for p, v := range s.closing {
		busy[p] = v
	}
	for p := range s.starting {
		busy[p] = true
	}
	s.mu.Unlock()
	if port, ok := s.allocq.reserve(no, freePorts(snap, busy)); ok {
		return sl, port, func() { s.allocq.release(no) }, nil
	}
	return geom.Slot{}, 0, nil, slotBusy(i18n.T("slot %d was just allocated, or the port pool (starting at %d, one port per slot: %d, skipping ports in use) has no free port", "格子 %d 刚被分配，或端口池（%d 起、按格子数 %d 个，被占的端口跳过）没有空闲端口"), no, instance.PortMin, len(snap.AllSlots))
}

// displayOfSlot returns the current state of the slot's monitor (nil if not found).
func displayOfSlot(snap *winmgr.Snapshot, slotNo int) *api.Display {
	sl, ok := geom.FindSlot(snap.AllSlots, slotNo)
	if !ok {
		return nil
	}
	for _, m := range snap.Mons {
		if m.Device == sl.Device {
			return &api.Display{Slot: slotNo, Device: m.Device, RefreshHz: m.RefreshHz, Scale: m.Scale, Adapter: m.Adapter, Output: m.Output, Name: m.Name}
		}
	}
	return nil
}

// instanceDisplay returns the monitor of the instance's slot and the monitor its window is really on (different when the window was moved to another monitor).
func (s *server) instanceDisplay(port int) *api.Display {
	snap, err := s.snapshot()
	if err != nil {
		return nil
	}
	var in *state.Inst
	s.store.View(func(st *state.State) {
		if x := st.Get(port); x != nil {
			c := *x
			in = &c
		}
	})
	if in == nil {
		return nil
	}
	win := ""
	// Use the registered main window: popup windows are stacked in the slot, often above it in Z order, and dragging one away must not look like the main window changing monitors
	if w, ok := snap.MainWindow(in.PID, in.HWND); ok && !w.Iconic {
		win = snap.MonitorOf(w.Frame)
	}
	d := displayOfSlot(snap, in.Slot)
	if d == nil {
		// The registered slot is not in the current layout (monitors changed, relayout in progress): fall back to the monitor the window is really on, with Slot 0
		for _, m := range snap.Mons {
			if m.Device == win {
				d = &api.Display{Device: m.Device, RefreshHz: m.RefreshHz, Scale: m.Scale, Adapter: m.Adapter, Output: m.Output, Name: m.Name}
			}
		}
		if d == nil {
			return nil
		}
	}
	d.WindowDevice = win
	return d
}

// observeDisplays is called in the loop: once a change of monitor settings has settled, it follows planDisplayChange to log,
// record display events and notify, runs a relayout if the slots changed, and wakes the allocation queue. This polling is the only
// place where monitor changes are detected.
func (s *server) observeDisplays(snap *winmgr.Snapshot) {
	changes, at, ok := s.displays.observe(snap.Mons, nowMS())
	if !ok || len(changes) == 0 {
		return
	}
	var insts []displayInst
	s.store.View(func(st *state.State) {
		evac := map[int]bool{}
		for _, p := range st.Evacuating {
			evac[p] = true
		}
		for _, in := range st.Sorted() {
			d := displayInst{Port: in.Port, Slot: in.Slot, Evacuating: evac[in.Port]}
			// An instance waiting to be moved stays where it is: judge by the monitor its main window is on now (the registered main window, as in instanceDisplay)
			if w, ok := snap.MainWindow(in.PID, in.HWND); d.Evacuating && ok && !w.Iconic {
				d.WindowDev = snap.MonitorOf(w.Frame)
			}
			insts = append(insts, d)
		}
	})
	s.layoutMu.Lock()
	a := planDisplayChange(changes, s.appliedSlots, snap.AllSlots, insts)
	s.layoutMu.Unlock()
	s.logf("monitor settings changed: %s", a.Log)
	for _, h := range a.Events {
		s.addPending(h.Port, state.Event{T: at, Kind: "display", Detail: h.Text})
	}
	s.flushPending()
	s.notify(state.Notice{Title: i18n.T("Monitor settings changed", "显示器设置变化"), Text: state.Truncate(a.Notice, 250)})
	if a.Relayout {
		s.relayout()
	}
	s.allocq.poke()
}
