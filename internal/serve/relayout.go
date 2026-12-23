package serve

// Platform-independent logic for changing slots: the list of waiting instances after a move, and the slot assignment for placing all.

import (
	"fmt"
	"sort"
	"strings"

	"github.com/bugstan/wingrid/internal/alloc"
	"github.com/bugstan/wingrid/internal/api"
	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/i18n"
	"github.com/bugstan/wingrid/internal/layout"
	"github.com/bugstan/wingrid/internal/state"
	"github.com/bugstan/wingrid/internal/winmgr"
)

// nextEvacuating returns the ports waiting for a free slot after a move. full means a relayout of all registered instances (layout.Relayout: monitor change,
// retry of waiting moves), whose result replaces the list. Otherwise it is a partial move of the instances on yielded monitors only
// (layout.PlanEvacuation): ports in the old list that it did not handle stay, moved ones are removed and newly waiting ones added. Replacing the whole
// list would lose instances still waiting after a monitor change, and retryEvacuations would no longer look for slots for them.
func nextEvacuating(old []int, moves map[int]int, waiting []int, full bool) []int {
	if full {
		return append([]int(nil), waiting...)
	}
	var out []int
	seen := map[int]bool{}
	for _, p := range append(append([]int(nil), old...), waiting...) {
		if _, moved := moves[p]; !moved && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

// placeAllPlan assigns slots for placing all instances: ports[i] is the port of instance i and cur[i] its current slot (0 if in none).
// others holds the slots occupied by ordinary windows, pending maps slots allocated to queued requests whose instances are not registered yet to their
// ports (hard reservations, see pendingReserved: an instance already registered in that slot under that port is the request itself and does not count).
func placeAllPlan(ports, cur []int, others map[int]bool, pending map[int]int, slots []geom.Slot) []int {
	instSlots := map[int]int{}
	for i, p := range ports {
		instSlots[p] = cur[i]
	}
	taken := pendingReserved(pending, instSlots)
	for no, v := range others {
		if v {
			taken[no] = true
		}
	}
	return state.AssignAll(cur, taken, slots)
}

// yieldIdentityError decides whether setYield may yield or reclaim monitor m in this snapshot: its identity must be readable. If it is not (session locked,
// display mode being switched), a yield could only record a temporary fallback key that does not identify the monitor later; an opening of the primary
// monitor would be voided as "the primary monitor changed" once the identity is readable again; and a reclaim would not find the record of this monitor
// (it cannot be looked up by device name, which after docking and renumbering could delete the record of another monitor).
func yieldIdentityError(m geom.Monitor, primaryDefault, yield bool) error {
	if m.IdentityKnown() {
		return nil
	}
	verb := map[bool]string{true: i18n.T("yield it", "让出"), false: i18n.T("reclaim it", "收回")}[yield]
	if m.Primary && primaryDefault {
		verb = map[bool]string{true: i18n.T("yield the primary monitor", "让出主屏"), false: i18n.T("open the primary monitor", "开放主屏")}[yield]
	}
	return api.Conflict(i18n.T("cannot read the monitor identity of %s right now (common while the session is locked or the display mode is switching), try again later to %s", "暂时读不到 %s 的显示器身份（锁屏或显示模式切换中途常见），稍后再%s"), m.Label, verb)
}

// resolveYieldMonitor finds the monitor for the argument of yield / reclaim (see geom.ResolveMonitor). The tray sends identity keys (containing "@"): if such a
// key is not found while the identity of some monitor cannot be read, report a conflict to retry later, as yieldIdentityError does, not that the monitor is gone.
func resolveYieldMonitor(mons []geom.Monitor, q string) (geom.Monitor, error) {
	m, err := geom.ResolveMonitor(mons, q)
	if err == nil {
		return m, nil
	}
	if strings.Contains(q, "@") {
		for _, x := range mons {
			if !x.IdentityKnown() {
				return m, api.Conflict("%s", i18n.T("cannot read the monitor identity right now (common while the session is locked or the display mode is switching), try again later", "暂时读不到显示器身份（锁屏或显示模式切换中途常见），稍后再试"))
			}
		}
	}
	return m, api.BadRequest("%v", err)
}

// registerSlot checks the allocated slot got against the applied layout before the instance is registered: if a monitor change caused a relayout in between,
// the number of got may now mean a slot on another monitor. The relayout kept the slot with the same number for this queued request (pendingReserved),
// so if its position differs, move there (returns true). In these cases do not move and stay in the rectangle of the allocation:
//   - the relayout has not run yet: applied (the applied layout) and cur (allocatable slots of the current snapshot) disagree on this number;
//     moving would stack windows for a moment and the relayout would move them again;
//   - the new layout has no such number (fewer slots, or on a yielded monitor): window tracking restores the window because its slot is gone;
//   - it would break a constraint of the request: the refresh rate of the monitor is below need.MinHz, or the slot with this number is on another
//     monitor for a group request (N>1, the group must share a monitor).
func registerSlot(got geom.Slot, applied, cur []geom.Slot, mons []geom.Monitor, need alloc.Need) (geom.Slot, bool) {
	a, okA := geom.FindSlot(applied, got.No)
	c, okC := geom.FindSlot(cur, got.No)
	if !okA || !okC || a.Device != c.Device || a.Rect != c.Rect {
		return got, false
	}
	if c.Device == got.Device && c.Rect == got.Rect {
		return got, false
	}
	if need.N > 1 && c.Device != got.Device {
		return got, false
	}
	hz := 0.0 // if the monitor is not found, a request with a refresh rate requirement is not met (as in alloc.Schedule)
	for _, m := range mons {
		if m.Device == c.Device {
			hz = m.RefreshHz
		}
	}
	if !geom.MeetsHz(hz, need.MinHz) {
		return got, false
	}
	return c, true
}

// relayout runs once a monitor change has settled (observeDisplays found different slots): recompute the slots and move the instances to new ones by layout.Relayout; those that do not fit wait for a free slot (they are not closed).
func (s *server) relayout() {
	s.layoutMu.Lock()
	defer s.layoutMu.Unlock()
	oldAll := s.appliedSlots
	snap, err := s.snapshot()
	if err != nil {
		return
	}
	insts, occupied, reserved := s.slotUsage(snap)
	moves, waiting := layout.Relayout(layout.FilterYielded(oldAll, snap.Yielded), snap.Slots, insts, occupied, reserved)
	s.applyMoves(snap, moves, waiting, true)
	s.appliedSlots = snap.AllSlots
	s.notify(state.Notice{Title: i18n.T("Monitors changed, slots laid out again", "显示器变化，已重排格子"),
		Text: fmt.Sprintf(i18n.T("Slots %d → %d; instances moved: %d, waiting for a free slot: %d.", "格子数 %d → %d；搬迁 %d 个实例，%d 个排队等空格子。"), len(oldAll), len(snap.AllSlots), len(moves), len(waiting))})
}

// evacuateAfterPrune moves the instances whose slots are still on the primary monitor to free slots on other monitors after its opening record became void (as yield does; those that do not fit wait, with a notification).
func (s *server) evacuateAfterPrune() {
	s.layoutMu.Lock()
	defer s.layoutMu.Unlock()
	snap, err := s.snapshot()
	if err != nil {
		s.logf("failed to move instances after the primary monitor opening record became void: %v", err)
		return
	}
	moves, waiting := s.evacuateYielded(snap)
	if len(moves) > 0 || len(waiting) > 0 {
		s.logf("primary monitor opening record void: moved %v, waiting %v", moves, waiting)
	}
	if len(waiting) > 0 {
		s.notify(state.Notice{Title: i18n.T("Primary monitor yielded by default again: instances waiting", "主屏恢复默认让出：有实例在排队"), Text: fmt.Sprintf(i18n.T("The primary monitor is no longer the one that was opened. %d instance(s) on it have no free slot (ports %v). They stay in place for now and move automatically once a slot is free.", "主屏已不是开放时的那块屏，主屏上 %d 个实例没有空格子（端口 %v），先留在原处，有空格子时自动搬过去。"), len(waiting), waiting)})
	}
}

// evacuateYielded moves the instances whose slots are on monitors without slot allocation (snap.Yielded) to other free slots and records those that do not fit as waiting. The caller holds layoutMu.
func (s *server) evacuateYielded(snap *winmgr.Snapshot) (map[int]int, []int) {
	insts, occupied, reserved := s.slotUsage(snap)
	moves, waiting := layout.PlanEvacuation(snap.AllSlots, snap.Yielded, insts, occupied, reserved)
	s.applyMoves(snap, moves, waiting, false)
	return moves, waiting
}

// slotUsage returns the current slots of the registered instances, the slots occupied by user windows (not instances; they only lower the priority) and
// the slots allocated to queued requests whose instances are not registered yet (hard reservations, see pendingReserved).
func (s *server) slotUsage(snap *winmgr.Snapshot) (map[int]int, map[int]bool, map[int]bool) {
	insts := map[int]int{}
	own := map[uintptr]bool{}
	s.store.View(func(st *state.State) {
		for _, in := range st.Sorted() {
			insts[in.Port] = in.Slot
		}
	})
	for _, pid := range snap.InstancePIDs() {
		for h := range snap.OwnWindows(pid) {
			own[h] = true
		}
	}
	reserved := pendingReserved(s.allocq.pendingSlots(), insts)
	occupied := map[int]bool{}
	for _, sl := range snap.Slots {
		for _, f := range winmgr.Frames(snap.Eligible(own)) {
			if geom.Occupies(f, sl.Rect) {
				occupied[sl.No] = true
			}
		}
	}
	return insts, occupied, reserved
}

// applyMoves moves instance windows as planned. waiting goes to the list of waiting moves (see nextEvacuating: full means a relayout of all instances, otherwise
// only a partial move off yielded monitors), which retryEvacuations retries periodically. The caller holds layoutMu.
func (s *server) applyMoves(snap *winmgr.Snapshot, moves map[int]int, waiting []int, full bool) {
	ports := make([]int, 0, len(moves))
	for p := range moves {
		ports = append(ports, p)
	}
	sort.Ints(ports)
	fg := winmgr.MarkForeground()
	var pids []uint32
	for _, port := range ports {
		sl, ok := geom.FindSlot(snap.Slots, moves[port])
		p := snap.InstanceByPort(port)
		if !ok || p == nil {
			continue
		}
		registered := ""
		s.store.View(func(st *state.State) {
			if in := st.Get(port); in != nil && in.PID == p.PID {
				registered = in.HWND
			}
		})
		w, ok := snap.MainWindow(p.PID, registered)
		if !ok {
			continue
		}
		pids = append(pids, p.PID)
		fr, br := winmgr.PlaceMain(w.HWND, sl.Rect)
		s.logf("port %d moved to slot %d", port, sl.No)
		if br != nil {
			s.logf("port %d moved to slot %d: %s", port, sl.No, br)
		}
		_ = s.store.Update(func(st *state.State) bool {
			if in := st.Get(port); in != nil && in.PID == p.PID {
				in.HWND, in.Slot, in.Placed = winmgr.HwndStr(w.HWND), sl.No, &fr
				in.AddEvent(state.Event{T: nowMS(), Kind: "place", Rect: &fr})
			}
			return true
		})
		// Window tracking decides by the new slot whether the window left it and where popup windows go; without this sync it would pull the main window back to the old slot and undo the relayout
		s.syncTracker(port)
	}
	winmgr.RestoreForeground(fg, pids)
	_ = s.store.Update(func(st *state.State) bool {
		st.Evacuating = nextEvacuating(st.Evacuating, moves, waiting, full)
		return true
	})
}

// retryEvacuations looks for free slots for the waiting instances: one Relayout over the currently usable slots (instances in place stay, those without a usable slot get a free one).
func (s *server) retryEvacuations() {
	s.layoutMu.Lock()
	defer s.layoutMu.Unlock()
	var waiting []int
	s.store.View(func(st *state.State) { waiting = append(waiting, st.Evacuating...) })
	if len(waiting) == 0 {
		return
	}
	snap, err := s.snapshot()
	if err != nil {
		return
	}
	insts, occupied, reserved := s.slotUsage(snap)
	moves, still := layout.Relayout(snap.Slots, snap.Slots, insts, occupied, reserved)
	if len(moves) > 0 || len(still) != len(waiting) {
		s.applyMoves(snap, moves, still, true)
	}
}

// pickRestoreSlot chooses the slot for an auto-restore by window tracking (prefer is the original slot, own the windows of the instance) and writes it to the
// registration under layoutMu: until the window is placed and OnRestored writes back, other paths that change slots already see it as occupied.
func (s *server) pickRestoreSlot(prefer int, own map[uintptr]bool) (geom.Slot, error) {
	s.layoutMu.Lock()
	defer s.layoutMu.Unlock()
	snap, err := s.snapshot()
	if err != nil {
		return geom.Slot{}, err
	}
	sl, err := snap.PickSlot(0, prefer, own)
	if err != nil {
		return sl, err
	}
	var pid uint32
	for _, w := range snap.Wins {
		if own[w.HWND] {
			pid = w.PID
			break
		}
	}
	if info, ok := snap.InstanceOf(pid); ok && pid != 0 {
		_ = s.store.Update(func(st *state.State) bool {
			if in := st.Get(info.Port); in != nil && in.PID == pid {
				in.Slot = sl.No
				return true
			}
			return false
		})
	}
	return sl, nil
}
