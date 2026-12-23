package serve

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bugstan/wingrid/internal/api"
	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/instance"
	"github.com/bugstan/wingrid/internal/state"
	"github.com/bugstan/wingrid/internal/winmgr"
)

func newStore(t *testing.T, alive func(uint32, int64) bool) *state.Store {
	t.Helper()
	st, err := state.Open(filepath.Join(t.TempDir(), "state.json"), alive)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// The port of an orphan instance being closed must not be allocated. The pool is as large as the total number of slots, so the snapshot needs slots (without any the pool is empty).
func TestFirstFreePortSkipsClosingPort(t *testing.T) {
	slots := []geom.Slot{{No: 1}, {No: 2}, {No: 3}}
	snap := &winmgr.Snapshot{AllSlots: slots, Slots: slots, Procs: map[uint32]*winmgr.Proc{}}
	ports := freePorts(snap, map[int]bool{instance.PortMin: true})
	if len(ports) == 0 {
		t.Fatal("there should be free ports")
	}
	if ports[0] == instance.PortMin {
		t.Fatalf("port %d is being closed and should not be allocated", ports[0])
	}
}

// A process that no longer exists (OpenProcess reports an invalid parameter) counts as exited; an existing one opens normally.
func TestOpenForCloseGone(t *testing.T) {
	proc, gone, err := openForClose(0xFFFFFFFC)
	if !gone || err != nil || proc != nil {
		t.Fatalf("a PID that does not exist should be gone: %v %v %v", proc, gone, err)
	}
	proc, gone, err = openForClose(uint32(os.Getpid()))
	if gone || err != nil || proc == nil {
		t.Fatalf("our own process should open: %v %v", gone, err)
	}
	proc.Close()
}

// Identity check without a reap plan and a live record: the snapshot must still have the same PID on this port.
func TestSamePortInstance(t *testing.T) {
	name, _ := instance.UserDirName(9533)
	snap := &winmgr.Snapshot{Procs: map[uint32]*winmgr.Proc{10: {PID: 10, Args: instance.Args{Main: true, Pipe: true, UserDir: name}}}}
	if !samePortInstance(snap, 9533, 10) {
		t.Fatal("the same PID should pass")
	}
	if samePortInstance(snap, 9533, 11) || samePortInstance(snap, 9534, 10) {
		t.Fatal("another PID or port should be refused")
	}
}

// Once the instance is gone, only a registration that matches the reap plan is deleted.
func TestForgetGoneMatchesExpected(t *testing.T) {
	s := &server{store: newStore(t, func(uint32, int64) bool { return true })}
	_ = s.store.Update(func(st *state.State) bool { st.Put(&state.Inst{Port: 9533, PID: 10, Created: 5}); return true })
	s.forgetGone(9533, &state.ReapPick{Port: 9533, PID: 11, Created: 5})
	if s.store.Copy().Get(9533) == nil {
		t.Fatal("a registration with another identity should not be deleted")
	}
	s.forgetGone(9533, &state.ReapPick{Port: 9533, PID: 10, Created: 5})
	if s.store.Copy().Get(9533) != nil {
		t.Fatal("the registration with the matching identity should be deleted")
	}
}

// Orphan: pipe mode, no managed connection (no live record, a live record of another PID, or adopted without a CDP connection) and a port that is not starting.
func TestIsOrphan(t *testing.T) {
	s := &server{live: map[int]*liveInst{9534: {port: 9534, pid: 20, link: &proxyLink{}}, 9536: {port: 9536, pid: 40}},
		starting: map[int]bool{9535: true}}
	cases := []struct {
		name string
		port int
		pid  uint32
		pipe bool
		want bool
	}{
		{"not managed, not starting", 9533, 10, true, true},
		{"not pipe mode", 9533, 10, false, false},
		{"managed with a connection", 9534, 20, true, false},
		{"another PID is managed", 9534, 21, true, true},
		{"starting (including a failed start that has not returned)", 9535, 30, true, false},
		{"adopted, no managed connection", 9536, 40, true, true},
	}
	for _, c := range cases {
		if got := s.isOrphan(c.port, c.pid, c.pipe); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
	delete(s.starting, 9535) // once the start has returned, a process whose exit is not confirmed is an orphan
	if !s.isOrphan(9535, 30, true) {
		t.Error("a process that is not managed after the start returned should be an orphan")
	}
}

// place refuses a starting port instead of adopting the instance that the start is registering a second time (port 9999 is outside the port pool, so no real instance is touched).
func TestPlaceRefusesStartingPort(t *testing.T) {
	s := &server{store: newStore(t, func(uint32, int64) bool { return true }), live: map[int]*liveInst{}, starting: map[int]bool{9999: true}}
	_, err := s.place(9999, 0, "")
	var se *api.StatusError
	if !errors.As(err, &se) || se.Code != 409 || !strings.Contains(se.Msg, "is starting") {
		t.Fatalf("a starting port should report 409 is starting: %v", err)
	}
}

// An instance cleaned up between the two reads (found dead by the PID check) returns a conflict instead of a nil pointer dereference.
func TestEventsInstanceCleanedBetweenReads(t *testing.T) {
	var calls atomic.Int32
	st := newStore(t, func(uint32, int64) bool { return calls.Add(1) <= 1 }) // alive only in the first check
	s := &server{store: st, pending: map[int][]state.Event{}, cdpStats: map[int]map[string]int{}}
	_ = st.Update(func(x *state.State) bool { x.Put(&state.Inst{Port: 9533, PID: 10, Created: 5}); return true })
	calls.Store(0)
	_, err := s.events(9533, 0)
	var se *api.StatusError
	if !errors.As(err, &se) || se.Code != 409 {
		t.Fatalf("should return a 409 conflict: %v", err)
	}
	if _, err := s.events(9999, 0); err == nil {
		t.Fatal("an unregistered port should return an error")
	}
}

// The registered HWND must be in the window list of the PID of this instance.
func TestHwndOwnedBy(t *testing.T) {
	ws := []winmgr.Window{{HWND: 0x10, PID: 7}, {HWND: 0x20, PID: 7}}
	if !hwndOwnedBy(ws, 0x20) {
		t.Fatal("a listed window should pass")
	}
	if hwndOwnedBy(ws, 0x30) || hwndOwnedBy(ws, 0) || hwndOwnedBy(nil, 0x10) {
		t.Fatal("a window that is not listed or 0 should be refused")
	}
}

// Also check again when the PID of the live record differs from the snapshot instance (the old instance exited, exited has not handled it yet).
func TestNeedsPortRecheck(t *testing.T) {
	pick := &state.ReapPick{Port: 9533, PID: 10, Created: 5}
	cases := []struct {
		name string
		exp  *state.ReapPick
		l    *liveInst
		want bool
	}{
		{"no plan, no record", nil, nil, true},
		{"another PID is managed", nil, &liveInst{pid: 9}, true},
		{"the same PID is managed", nil, &liveInst{pid: 10}, false},
		{"with a reap plan", pick, nil, false},
		{"with a plan and another PID", pick, &liveInst{pid: 9}, false},
	}
	for _, c := range cases {
		if got := needsPortRecheck(c.exp, c.l, 10); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}
