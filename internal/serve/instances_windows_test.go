package serve

import (
	"testing"

	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/instance"
	"github.com/bugstan/wingrid/internal/layout"
	"github.com/bugstan/wingrid/internal/state"
	"github.com/bugstan/wingrid/internal/winmgr"
)

func TestFullPortPoolIsWaitable(t *testing.T) {
	snap := &winmgr.Snapshot{Procs: map[uint32]*winmgr.Proc{}}
	for port := instance.PortMin; port <= instance.PortMax; port++ {
		name, _ := instance.UserDirName(port)
		snap.Procs[uint32(port)] = &winmgr.Proc{Args: instance.Args{Main: true, Pipe: true, UserDir: name}}
	}
	if got := freePorts(snap, nil); len(got) != 0 {
		t.Fatalf("a full port pool should lead to waiting for resources: %v", got)
	}
}

func TestSnapshotDoesNotOverwriteAppliedLayout(t *testing.T) {
	old := []geom.Slot{{No: 1, Device: "DISPLAY2", Rect: geom.Rect{X: 1920, W: 640, H: 1040}}}
	latest := []geom.Slot{{No: 1, Device: "DISPLAY2", Rect: geom.Rect{X: 1920, W: 640, H: 1080}}}
	s := &server{appliedSlots: old}
	// An ordinary status query sees the new layout before the debounced relayout runs.
	s.cacheSlots(&winmgr.Snapshot{Slots: latest, AllSlots: latest})
	moves, waiting := layout.Relayout(s.appliedSlots, s.slots, map[int]int{9533: 1}, nil, nil)
	if moves[9533] != 1 || len(waiting) != 0 {
		t.Fatalf("the layout change should still be noticed and the instance moved after an ordinary query: %v %v", moves, waiting)
	}
}

// An adopted instance has no link: liveProxy must not panic, and pollActivity skips the instance because of its result.
func TestLiveProxyToleratesAdoptedInstanceWithoutLink(t *testing.T) {
	adopted := &liveInst{port: 9533, pid: 42} // adopted by moveAndAdopt: only proc, no link
	if pl, ok := liveProxy(adopted, 42); ok || pl != nil {
		t.Fatalf("without a link it should return false: %v %v", pl, ok)
	}
	if _, ok := liveProxy(nil, 42); ok {
		t.Fatal("without a record it should return false")
	}
	if _, ok := liveProxy(adopted, 43); ok {
		t.Fatal("with another PID it should return false")
	}
	withLink := &liveInst{port: 9534, pid: 43, link: &proxyLink{}}
	if pl, ok := liveProxy(withLink, 43); !ok || pl == nil {
		t.Fatal("an existing proxy connection should be returned")
	}
}

// The slot of a registered instance whose process is still running goes into Reserved; one whose process is gone or whose slot is no longer usable does not.
func TestReservationsFromStore(t *testing.T) {
	name9333, _ := instance.UserDirName(9533)
	slots := []geom.Slot{{No: 1}, {No: 2}}
	snap := &winmgr.Snapshot{Slots: slots, Procs: map[uint32]*winmgr.Proc{
		10: {Args: instance.Args{Main: true, Pipe: true, UserDir: name9333}},
	}}
	st := &state.State{}
	st.Put(&state.Inst{Port: 9533, PID: 10, Slot: 2})
	st.Put(&state.Inst{Port: 9534, PID: 11, Slot: 1}) // the process is gone
	got := reservations(snap, st)
	if len(got) != 1 || got[0] != (winmgr.Reservation{Slot: 2, PID: 10}) {
		t.Fatalf("reserved by registration: %v", got)
	}
	snap.Slots = slots[:1] // the monitor of slot 2 is yielded
	if got = reservations(snap, st); len(got) != 0 {
		t.Fatalf("an unusable slot does not count: %v", got)
	}
}
