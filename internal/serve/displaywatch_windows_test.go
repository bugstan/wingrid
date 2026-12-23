package serve

import (
	"strings"
	"testing"

	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/state"
	"github.com/bugstan/wingrid/internal/winmgr"
)

// A monitor change found by polling (a refresh rate change that leaves the slots unchanged): observeDisplays records display events for the instances on that monitor (timed when the change was first observed),
// sends the "Monitor settings changed" notification and wakes the allocation queue; with unchanged slots there is no relayout (the layout in effect stays). The snapshot is constructed: no real monitors are read and no windows are moved.
func TestObserveDisplaysActions(t *testing.T) {
	base := planMons()
	cur := planMons()
	cur[2].RefreshHz = 60 // DISPLAY9
	slots, _ := geom.ComputeSlots(base)
	no := map[string]int{}
	for _, sl := range slots {
		if no[sl.Device] == 0 {
			no[sl.Device] = sl.No
		}
	}
	st := newStore(t, func(uint32, int64) bool { return true })
	_ = st.Update(func(x *state.State) bool {
		x.Put(&state.Inst{Port: 9533, PID: 10, Created: 5, Slot: no["DISPLAY1"]})
		x.Put(&state.Inst{Port: 9534, PID: 11, Created: 5, Slot: no["DISPLAY9"]})
		return true
	})
	s := &server{store: st, pending: map[int][]state.Event{}, cdpStats: map[int]map[string]int{}, allocq: newAllocQueue(), appliedSlots: slots}
	// The change was seen once (first seen 3 seconds ago); seeing it again in this sample makes it take effect
	pendingAt := nowMS() - 3000
	s.displays = displayWatch{applied: base, appliedOK: true, pending: displaySig(cur), pendingAt: pendingAt}
	s.observeDisplays(&winmgr.Snapshot{Mons: cur, AllSlots: slots, Slots: slots})

	var got map[int][]state.Event
	st.View(func(x *state.State) {
		got = map[int][]state.Event{}
		for _, in := range x.Sorted() {
			got[in.Port] = append(got[in.Port], in.Events...)
		}
	})
	if n := len(got[9533]); n != 0 {
		t.Errorf("an instance on DISPLAY1 is not affected but got %d events: %+v", n, got[9533])
	}
	if ev := got[9534]; len(ev) != 1 || ev[0].Kind != "display" || ev[0].T != pendingAt || !strings.Contains(ev[0].Detail, "DISPLAY9 refresh rate 120 → 60 Hz") {
		t.Errorf("the instance on DISPLAY9 should get a display event: %+v", ev)
	}
	if len(s.notices) != 1 || !strings.Contains(s.notices[0], "Monitor settings changed: DISPLAY9 refresh rate 120 → 60 Hz. The monitors of ports [9534]") {
		t.Errorf("notifications: %q", s.notices)
	}
	select {
	case <-s.allocq.kick:
	default:
		t.Error("should wake the allocation queue")
	}
	if !slotsEqual(s.appliedSlots, slots) {
		t.Error("no relayout expected when the slots did not change")
	}
	// Sampling the same settings again does not trigger anything
	s.observeDisplays(&winmgr.Snapshot{Mons: cur, AllSlots: slots, Slots: slots})
	if len(s.notices) != 1 {
		t.Errorf("a change should be handled only once: %q", s.notices)
	}
}
