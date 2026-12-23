package serve

// Placing windows and pausing auto-restore (/place, /hold, /release), showing an instance to the user.

import (
	"fmt"
	"strconv"

	"github.com/bugstan/wingrid/internal/api"
	"github.com/bugstan/wingrid/internal/chromeproc"
	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/i18n"
	"github.com/bugstan/wingrid/internal/state"
	"github.com/bugstan/wingrid/internal/winmgr"
)

// place puts the window of an instance into a slot: the given one, which must be free; otherwise the current or registered slot; otherwise the first free one.
// An unregistered instance is adopted here (registered and tracked; without a CDP connection it is still an orphan that the periodic check closes,
// see isOrphan). Starting ports are not adopted.
func (s *server) place(port, want int, owner string) (any, error) {
	s.layoutMu.Lock()
	defer s.layoutMu.Unlock()
	snap, err := s.snapshot()
	if err != nil {
		return nil, err
	}
	// Check only after taking the lock and the snapshot (as placeAll does): a new start may have taken the port while waiting for the lock
	if s.isStarting(port) {
		// The start is registering this instance; adopting it as well would create a second live record
		return nil, api.Conflict(i18n.T("port %d is starting, place it later", "端口 %d 正在启动，稍后再摆放"), port)
	}
	p := snap.InstanceByPort(port)
	if p == nil {
		return nil, api.Conflict(i18n.T("no running Chrome instance on port %d", "端口 %d 没有运行中的 Chrome 实例"), port)
	}
	registered := ""
	s.store.View(func(st *state.State) {
		if in := st.Get(port); in != nil && in.PID == p.PID {
			registered = in.HWND
		}
	})
	w, ok := snap.MainWindow(p.PID, registered)
	if !ok {
		return nil, api.Conflict(i18n.T("Chrome on port %d (PID %d) has no top-level window", "端口 %d 的 Chrome（PID %d）没有顶层窗口"), port, p.PID)
	}
	cur := 0
	if !w.Iconic && !w.Zoomed {
		cur = geom.CurrentSlot(w.Frame, snap.Slots)
	}
	if cur == 0 {
		s.store.View(func(st *state.State) {
			if in := st.Get(port); in != nil && in.PID == p.PID {
				cur = in.Slot
			}
		})
	}
	slot, err := snap.PickSlot(want, cur, snap.OwnWindows(p.PID))
	if err != nil {
		return nil, api.Conflict("%v", err)
	}
	fr := s.moveAndAdopt(snap, p, w, slot, owner)
	return map[string]any{"port": port, "pid": p.PID, "slot": slot.No, "slotRect": slot.Rect, "hwnd": winmgr.HwndStr(w.HWND), "windowRect": fr, "exact": fr == slot.Rect}, nil
}

// moveAndAdopt places the window without activating it, registers (adopts) the instance and connects window tracking.
func (s *server) moveAndAdopt(snap *winmgr.Snapshot, p *winmgr.Proc, w winmgr.Window, slot geom.Slot, owner string) geom.Rect {
	port := 0
	if info, ok := snap.InstanceOf(p.PID); ok {
		port = info.Port
	}
	fg := winmgr.MarkForeground()
	winmgr.SetNoActivate(w.HWND, true)
	fr, br := winmgr.PlaceMain(w.HWND, slot.Rect)
	winmgr.RestoreForeground(fg, []uint32{p.PID})
	if br != nil {
		s.logf("port %d placed in slot %d: %s", port, slot.No, br)
	}
	created, _ := winmgr.ProcessCreated(p.PID)
	now := nowMS()
	var hold, peek bool
	_ = s.store.Update(func(st *state.State) bool {
		in := st.Get(port)
		if in == nil || in.PID != p.PID {
			if owner == "" {
				owner = fmt.Sprintf(i18n.T("adopted %d", "收编 %d"), port)
			}
			in = &state.Inst{Port: port, PID: p.PID, Created: created, Owner: owner, StartedAt: now, Mode: "pipe"}
			st.Put(in)
		}
		in.HWND, in.Slot, in.Placed = winmgr.HwndStr(w.HWND), slot.No, &fr
		in.AddEvent(state.Event{T: now, Kind: "place", Rect: &fr})
		hold, peek = in.Hold, in.Peek
		return true
	})
	s.mu.Lock()
	l := s.live[port]
	s.mu.Unlock()
	if l == nil || l.pid != p.PID {
		if proc, err := chromeproc.Open(p.PID); err == nil {
			s.addLive(&liveInst{port: port, pid: p.PID, created: created, proc: proc})
		}
	}
	s.tracker.Set(port, winmgr.Tracked{PID: p.PID, HWND: w.HWND, Slot: slot.No, Placed: &fr, Hold: hold, Peek: peek})
	return fr
}

// placeAll arranges all instances (also unregistered ones) into slots again: an instance keeps its current slot unless another window occupies it or
// it is allocated to a queued request; the others go to free slots in order. dry only returns the plan.
func (s *server) placeAll(dry bool) (any, error) {
	s.layoutMu.Lock()
	defer s.layoutMu.Unlock()
	snap, err := s.snapshot()
	if err != nil {
		return nil, err
	}
	type item struct {
		port int
		p    *winmgr.Proc
		w    winmgr.Window
	}
	var items []item
	own := map[uintptr]bool{}
	st := s.store.Copy()
	for _, pid := range snap.InstancePIDs() {
		info, _ := snap.InstanceOf(pid)
		if s.isStarting(info.Port) {
			continue // the start is registering it, do not adopt it as well
		}
		registered := ""
		if in := st.Get(info.Port); in != nil && in.PID == pid {
			registered = in.HWND
		}
		w, ok := snap.MainWindow(pid, registered)
		if !ok {
			continue
		}
		items = append(items, item{info.Port, snap.Procs[pid], w})
		for h := range snap.OwnWindows(pid) {
			own[h] = true
		}
	}
	others := map[int]bool{}
	for _, sl := range snap.Slots {
		for _, f := range winmgr.Frames(snap.Eligible(own)) {
			if geom.Occupies(f, sl.Rect) {
				others[sl.No] = true
			}
		}
	}
	cur, ports := make([]int, len(items)), make([]int, len(items))
	for i, it := range items {
		ports[i] = it.port
		if !it.w.Iconic && !it.w.Zoomed {
			cur[i] = geom.CurrentSlot(it.w.Frame, snap.Slots)
		}
		if in := st.Get(it.port); cur[i] == 0 && in != nil && in.PID == it.p.PID {
			cur[i] = in.Slot
		}
	}
	plan := placeAllPlan(ports, cur, others, s.allocq.pendingSlots(), snap.Slots)
	var out []map[string]any
	for i, it := range items {
		r := map[string]any{"port": it.port, "from": cur[i], "slot": plan[i]}
		if plan[i] == 0 {
			r["error"] = i18n.T("no free slot", "没有空格子")
		} else if !dry {
			sl, _ := geom.FindSlot(snap.Slots, plan[i])
			fr := s.moveAndAdopt(snap, it.p, it.w, sl, "")
			r["windowRect"], r["exact"] = fr, fr == sl.Rect
		}
		out = append(out, r)
	}
	return map[string]any{"dry": dry, "placed": out}, nil
}

func (s *server) syncTracker(port int) {
	var in *state.Inst
	s.store.View(func(st *state.State) {
		if x := st.Get(port); x != nil {
			cp := *x
			in = &cp
		}
	})
	s.mu.Lock()
	l := s.live[port]
	s.mu.Unlock()
	if in == nil || l == nil || l.pid != in.PID {
		return
	}
	h, _ := strconv.ParseUint(trim0x(in.HWND), 16, 64)
	s.tracker.Set(port, winmgr.Tracked{PID: in.PID, HWND: uintptr(h), Slot: in.Slot, Placed: in.Placed, Hold: in.Hold, Peek: in.Peek})
}

// setHold pauses or resumes auto-restore; resuming also ends "bring to front".
func (s *server) setHold(port int, hold bool) (any, error) {
	found := false
	_ = s.store.Update(func(st *state.State) bool {
		in := st.Get(port)
		if in == nil {
			return false
		}
		found = true
		in.Hold = hold
		if !hold {
			in.Peek = false
		}
		return true
	})
	if !found {
		return nil, api.Conflict(i18n.T("port %d is not registered (adopt an unregistered instance with place first)", "端口 %d 没有登记（未登记的实例先 place 收编）"), port)
	}
	s.syncTracker(port)
	return map[string]any{"port": port, "hold": hold}, nil
}

// holdAll pauses or resumes auto-restore for all instances.
func (s *server) holdAll(hold bool) any {
	var ports []int
	_ = s.store.Update(func(st *state.State) bool {
		for _, in := range st.Sorted() {
			in.Hold = hold
			if !hold {
				in.Peek = false
			}
			ports = append(ports, in.Port)
		}
		return len(ports) > 0
	})
	for _, p := range ports {
		s.syncTracker(p)
	}
	return map[string]any{"ports": ports, "hold": hold}
}

// peek is "bring to front" in the tray: pause auto-restore, remove WS_EX_NOACTIVATE and activate the window; a second click puts it back into its slot and resumes.
func (s *server) peek(port int) {
	var in *state.Inst
	s.store.View(func(st *state.State) {
		if x := st.Get(port); x != nil {
			cp := *x
			in = &cp
		}
	})
	if in == nil {
		return
	}
	if in.Peek {
		go func() {
			_, _ = s.place(port, 0, "")
			_, _ = s.setHold(port, false)
		}()
		return
	}
	h, _ := strconv.ParseUint(trim0x(in.HWND), 16, 64)
	// The registered HWND may have been destroyed and reused by another process: continue only if it is still a top-level window of the PID of this instance, otherwise touch neither the state nor the window.
	snap, err := s.snapshot()
	if err != nil || !hwndOwnedBy(snap.ChromeWindows(in.PID), uintptr(h)) {
		s.logf("port %d: registered window %s no longer belongs to PID %d, not bringing it to the front", port, in.HWND, in.PID)
		return
	}
	_ = s.store.Update(func(st *state.State) bool {
		if x := st.Get(port); x != nil {
			x.Hold, x.Peek = true, true
		}
		return true
	})
	s.syncTracker(port)
	if h != 0 {
		winmgr.SetNoActivate(uintptr(h), false)
		winmgr.Activate(uintptr(h))
	}
}

// hwndOwnedBy reports whether the window handle is among the top-level windows of the instance.
func hwndOwnedBy(ws []winmgr.Window, h uintptr) bool {
	if h == 0 {
		return false
	}
	for _, w := range ws {
		if w.HWND == h {
			return true
		}
	}
	return false
}
