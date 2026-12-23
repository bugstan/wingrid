package state

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/winmgr"
)

func aliveSet(pids ...uint32) func(uint32, int64) bool {
	m := map[uint32]bool{}
	for _, p := range pids {
		m[p] = true
	}
	return func(pid uint32, _ int64) bool { return m[pid] }
}

func TestPruneReleasesLocks(t *testing.T) {
	s := NewState()
	s.Put(&Inst{Port: 9534, PID: 1})
	s.Put(&Inst{Port: 9535, PID: 2})
	s.AcquireUnits("rec", Holder{Port: 9534, PID: 1}, 0, 1)
	s.AcquireUnits("site-74", Holder{Port: 9535, PID: 2}, 0, 1)
	gone, changed := s.Prune(aliveSet(2))
	if !changed || !reflect.DeepEqual(gone, []int{9534}) || s.Get(9534) != nil || s.Get(9535) == nil {
		t.Fatalf("wrong result: %v %v", gone, s.Instances)
	}
	if _, ok := s.Locks["rec"]; ok {
		t.Error("the recording lock should be released when the holding instance exits")
	}
	if s.Locks["site-74"].Holders[0].Port != 9535 {
		t.Error("a live holder should not be released")
	}
}

func TestLockQueueFIFO(t *testing.T) {
	s := NewState()
	a, b, c := Holder{Port: 9534, PID: 1}, Holder{Port: 9535, PID: 2}, Holder{Port: 9536, PID: 3}
	if ok, _, _ := s.AcquireUnits("site-65", a, 1000, 1); !ok {
		t.Fatal("a free lock should be acquired")
	}
	if ok, _, _ := s.AcquireUnits("site-65", a, 1100, 1); !ok {
		t.Fatal("the holder should be able to acquire it again")
	}
	if ok, h, pos := s.AcquireUnits("site-65", b, 1200, 1); ok || h.Port != 9534 || pos != 1 {
		t.Fatalf("b should be first in the queue: %v %v %d", ok, h, pos)
	}
	if ok, _, pos := s.AcquireUnits("site-65", c, 1300, 1); ok || pos != 2 {
		t.Fatalf("c should be second in the queue: %d", pos)
	}
	if _, err := s.Release("site-65", 9535, 2, 0); err == nil {
		t.Error("only the holder may release")
	}
	if _, err := s.Release("site-65", 9534, 1, 0); err != nil {
		t.Fatal(err)
	}
	// c refreshes first but still does not get it: b is ahead
	if ok, _, pos := s.AcquireUnits("site-65", c, 2000, 1); ok || pos != 2 {
		t.Fatalf("c should not jump the queue: %v %d", ok, pos)
	}
	if ok, _, _ := s.AcquireUnits("site-65", b, 2100, 1); !ok {
		t.Fatal("b at the head of the queue should get it")
	}
	if ok, _, pos := s.AcquireUnits("site-65", c, 2200, 1); ok || pos != 1 {
		t.Fatalf("c should move up to first: %d", pos)
	}
	// b's instance exits: the lock is released and c gets it
	s.Prune(aliveSet(3))
	if ok, _, _ := s.AcquireUnits("site-65", c, 2300, 1); !ok {
		t.Fatal("c should get it after the holder exited")
	}
}

func TestLockStaleWaiterAndLeave(t *testing.T) {
	s := NewState()
	a, b, c := Holder{Port: 9534, PID: 1}, Holder{Port: 9535, PID: 2}, Holder{Port: 9536, PID: 3}
	s.AcquireUnits("rec", a, 0, 1)
	s.AcquireUnits("rec", b, 100, 1)
	s.AcquireUnits("rec", c, 200, 1)
	s.Release("rec", 9534, 1, 0)
	// b's waiting process no longer refreshes (it gave up): after WaiterStaleMS c gets the lock
	if ok, _, _ := s.AcquireUnits("rec", c, 200+WaiterStaleMS+1, 1); !ok {
		t.Fatal("a stale waiter should be skipped")
	}
	s.Release("rec", 9536, 3, 0)
	s.AcquireUnits("rec", a, 10000, 1)
	s.AcquireUnits("rec", b, 10001, 1)
	s.LeaveQueue("rec", 9535)
	if len(s.Locks["rec"].Queue) != 0 {
		t.Error("LeaveQueue should remove it from the queue")
	}
}

func TestLockName(t *testing.T) {
	for _, in := range []string{"site-65", "login", "a.b_c-1", "65", "rec", strings.Repeat("a", 64)} {
		if got, err := LockName(in); err != nil || got != in {
			t.Errorf("%s → %s %v", in, got, err)
		}
	}
	for _, in := range []string{"", "-a", ".a", "Site-65", "a b", "登录", strings.Repeat("a", 65)} {
		if _, err := LockName(in); err == nil {
			t.Errorf("%q should be rejected", in)
		}
	}
}

func TestEventsRing(t *testing.T) {
	in := &Inst{}
	in.AddEvent(Event{T: 1000, Kind: "move"})
	in.AddEvent(Event{T: 1200, Kind: "move"}) // merged
	in.AddEvent(Event{T: 1450, Kind: "move"}) // 250 after the last one, still merged
	in.AddEvent(Event{T: 2000, Kind: "move"}) // 550 apart, a new entry
	in.AddEvent(Event{T: 2100, Kind: "minimize"})
	if len(in.Events) != 3 || in.Events[0].Until != 1450 {
		t.Fatalf("wrong merging: %+v", in.Events)
	}
	if got := EventsSince(in.Events, 1400); len(got) != 3 {
		t.Errorf("an event lasting until 1450 should count for since=1400: %+v", got)
	}
	if got := EventsSince(in.Events, 2050); len(got) != 1 || got[0].Kind != "minimize" {
		t.Errorf("wrong since filter: %+v", got)
	}
	if got := EventsSince(in.Events, 9999); got == nil || len(got) != 0 {
		t.Error("an empty array should be returned when there are no events")
	}
	for i := range MaxEvents + 50 {
		in.AddEvent(Event{T: int64(10000 + i*1000), Kind: "move"})
	}
	if len(in.Events) != MaxEvents || in.Events[len(in.Events)-1].T != int64(10000+(MaxEvents+49)*1000) {
		t.Errorf("the ring buffer should keep only the last %d: %d", MaxEvents, len(in.Events))
	}
}

func TestActivityIdle(t *testing.T) {
	a := &Activity{}
	blank := []Page{{Type: "page", URL: "about:blank"}, {Type: "service_worker", URL: "https://x/sw.js"}}
	UpdateActivity(a, blank, 1000)
	if a.BlankSince != 1000 || a.LastChange != 1000 || a.Pages != 1 {
		t.Fatalf("%+v", a)
	}
	UpdateActivity(a, []Page{{Type: "page", URL: "chrome://newtab/"}}, 5000)
	if a.BlankSince != 1000 || IdleFor(a, 1000+IdleThreshold) != IdleThreshold {
		t.Errorf("a new tab page also counts as blank, and idle time starts at the first blank: %+v", a)
	}
	UpdateActivity(a, []Page{{Type: "page", URL: "http://localhost:5182/play/", Title: "example page"}}, 9000)
	if a.BlankSince != 0 || a.LastChange != 9000 || IdleFor(a, 99999) != 0 {
		t.Errorf("not idle after a page was opened: %+v", a)
	}
	UpdateActivity(a, []Page{{Type: "page", URL: "http://localhost:5182/play/", Title: "example page"}}, 20000)
	if a.LastChange != 9000 {
		t.Error("LastChange should not move without a change")
	}
	UpdateActivity(a, []Page{{Type: "page", URL: "about:blank"}}, 30000)
	if a.BlankSince != 30000 {
		t.Error("going back to a blank page should restart the timer")
	}
}

func TestReapSelect(t *testing.T) {
	const now, older, idle = 10_000_000, 7_200_000, 600_000
	got := ReapSelect([]ReapCand{
		{Port: 9533, Registered: false, IdleMS: 700_000},                   // unregistered and idle: reaped
		{Port: 9534, Registered: false, IdleMS: 0, StartedAt: 0},           // unregistered, in use: not reaped
		{Port: 9536, Registered: true, StartedAt: 1_000_000},               // older than --older
		{Port: 9537, Registered: true, StartedAt: now - 60_000, IdleMS: 1}, // in use
	}, now, older, idle)
	want := []ReapPick{{Port: 9533, Reason: "idle 11 min"}, {Port: 9536, Reason: "started more than 120 minutes ago"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%v\nwant %v", got, want)
	}
}

func TestReapPreservesProcessIdentity(t *testing.T) {
	picks := ReapSelect([]ReapCand{{Port: 9533, PID: 10, Created: 100, Registered: true, IdleMS: 1000}}, 1000, 0, 1)
	if len(picks) != 1 || !picks[0].Matches(10, 100) {
		t.Fatalf("the reap plan must keep the original process identity: %v", picks)
	}
	if picks[0].Matches(20, 200) || picks[0].Matches(10, 200) {
		t.Fatal("a reused port or PID should not match the original reap plan")
	}
}

func TestAssignAll(t *testing.T) {
	slots, _ := geom.ComputeSlots(machine())
	slots = slots[:8] // the slots of the primary monitor (from 9) are yielded by default and not assigned
	// Instance A is in 1, B also in 1 (overlapping), C minimized, D in 4, which a user window occupies; user windows occupy 4 to 8
	others := map[int]bool{4: true, 5: true, 6: true, 7: true, 8: true}
	got := AssignAll([]int{1, 1, 0, 4}, others, slots)
	if !reflect.DeepEqual(got, []int{1, 2, 3, 0}) {
		t.Errorf("assigned %v, want [1 2 3 0]", got)
	}
}

func TestWindowTitle(t *testing.T) {
	if WindowTitle("agentA", 9539) != "agentA" || WindowTitle("", 9536) != "Instance 9536" {
		t.Error("wrong window name")
	}
}

func TestExcludeReason(t *testing.T) {
	w := winmgr.WinInfo{Visible: true, Title: "x", Frame: geom.Rect{X: 0, Y: 0, W: 1, H: 1}, Cloaked: true}
	if winmgr.ExcludeReason(w) != "cloaked" {
		t.Error(winmgr.ExcludeReason(w))
	}
	if !strings.Contains(winmgr.ExcludeReason(winmgr.WinInfo{Visible: true, Title: "x", Class: "Progman", Frame: geom.Rect{X: 0, Y: 0, W: 1, H: 1}}), "desktop") {
		t.Error("the desktop should be excluded")
	}
}

func TestFiletimeToUnixMS(t *testing.T) {
	// Measured at about 2026-09-29 06:56:31.xx
	if ms := FiletimeToUnixMS(134351125952099284); ms != 1790638995209 {
		t.Error(ms)
	}
}

func TestDurText(t *testing.T) {
	if DurText(25_000) != "25 s" || DurText(700_000) != "11 min" {
		t.Error(DurText(25_000), DurText(700_000))
	}
}

func TestWindowMoved(t *testing.T) {
	if WindowMoved([]Event{{Kind: "cdp:block:Page.bringToFront"}, {Kind: "focus:foreground"}}) {
		t.Error("proxy and focus records do not count as moving the window")
	}
	if !WindowMoved([]Event{{Kind: "cdp:rewrite:Target.createTarget"}, {Kind: "move"}}) {
		t.Error("move counts")
	}
}

// Layout of the test machine (physical pixels), the same as in the tests of internal/geom.
func machine() []geom.Monitor {
	return []geom.Monitor{
		{Device: "DISPLAY5", Primary: true, Bounds: geom.Rect{X: 0, Y: 0, W: 2560, H: 1440}, Work: geom.Rect{X: 0, Y: 0, W: 2560, H: 1392}, Scale: 1},
		{Device: "DISPLAY9", Bounds: geom.Rect{X: -1440, Y: -402, W: 1440, H: 2560}, Work: geom.Rect{X: -1440, Y: -402, W: 1440, H: 2512}, Scale: 1},
		{Device: "DISPLAY1", Bounds: geom.Rect{X: 2560, Y: 0, W: 2560, H: 1600}, Work: geom.Rect{X: 2560, Y: 0, W: 2560, H: 1528}, Scale: 1.5},
	}
}

func TestRecordingCapacityAtomicFIFO(t *testing.T) {
	s := NewState()
	a := Holder{Port: 9534, PID: 1, Created: 11, Units: 2}
	b := Holder{Port: 9535, PID: 2, Created: 22, Units: 2}
	c := Holder{Port: 9536, PID: 3, Created: 33, Units: 1}
	if ok, _, _ := s.AcquireUnits("rec", a, 1000, 3); !ok {
		t.Fatal("reserving two recordings failed")
	}
	if ok, _, pos := s.AcquireUnits("rec", b, 1100, 3); ok || pos != 1 {
		t.Fatal("a request for two must wait as a whole when fewer are left")
	}
	if ok, _, pos := s.AcquireUnits("rec", c, 1200, 3); ok || pos != 2 {
		t.Fatal("a request for one must not overtake the head of the queue")
	}
	if units, err := s.Release("rec", a.Port, a.PID, a.Created); err != nil || units != 2 {
		t.Fatal(units, err)
	}
	if ok, _, _ := s.AcquireUnits("rec", b, 1300, 3); !ok {
		t.Fatal("the head of the queue should get two")
	}
	if ok, _, _ := s.AcquireUnits("rec", c, 1400, 3); !ok {
		t.Fatal("the remaining one should be available")
	}
	if got := len(s.Locks["rec"].Holders); got != 2 {
		t.Fatalf("%d holders", got)
	}
	if _, err := s.Release("rec", b.Port, b.PID, b.Created); err != nil {
		t.Fatal(err)
	}
	if got := s.Locks["rec"].Holders[0].Port; got != c.Port {
		t.Fatalf("released another holder by mistake: %d", got)
	}
}

func TestRecordingLegacyLockRemainsExclusive(t *testing.T) {
	s := NewState()
	a := Holder{Port: 9534, PID: 1, Created: 11, Units: 1}
	legacy := Holder{Port: 9535, PID: 2, Created: 22}
	if ok, _, _ := s.AcquireUnits("rec", a, 1000, 6); !ok {
		t.Fatal("reservation failed")
	}
	if ok, _, _ := s.AcquireUnits("rec", legacy, 1100, 6); ok {
		t.Fatal("an old-style lock must wait until all recordings are released")
	}
	s.Release("rec", a.Port, a.PID, a.Created)
	if ok, _, _ := s.AcquireUnits("rec", legacy, 1200, 6); !ok {
		t.Fatal("an old-style lock should take the whole capacity")
	}
	if ok, _, _ := s.AcquireUnits("rec", a, 1300, 6); ok {
		t.Fatal("must not record in parallel with an old-style recording")
	}
}

func TestRecordingPruneAllHoldersByIdentity(t *testing.T) {
	s := NewState()
	for i := 1; i <= 3; i++ {
		s.AcquireUnits("rec", Holder{Port: 9533 + i, PID: uint32(i), Created: int64(i), Units: 1}, 1000, 3)
	}
	s.Prune(func(pid uint32, created int64) bool { return pid == 2 && created == 2 })
	h := s.Locks["rec"].Holders
	if len(h) != 1 || h[0].PID != 2 {
		t.Fatalf("holders were not all cleaned up by process identity: %+v", h)
	}
}

func TestBlankURL(t *testing.T) {
	for _, u := range []string{"", "about:blank", "data:text/html,", "chrome://newtab/", "chrome://new-tab-page/"} {
		if !BlankURL(u) {
			t.Errorf("%q should count as a blank page", u)
		}
	}
	for _, u := range []string{"data:text/html,<p>x</p>", "http://localhost:5181/", "https://example.com/"} {
		if BlankURL(u) {
			t.Errorf("%q should not count as a blank page", u)
		}
	}
}

// Thresholds of /reap: empty takes the default (idle takes WINGRID_IDLE when that is larger), 0 turns the condition
// off, negative values or values below 2h / 30m are rejected.
func TestReapLimits(t *testing.T) {
	for _, c := range []struct {
		older, idle string
		def         time.Duration
		wo, wi      time.Duration
	}{
		{"", "", 10 * time.Minute, 2 * time.Hour, 30 * time.Minute},
		{"", "", time.Hour, 2 * time.Hour, time.Hour},
	} {
		o, i, err := ReapLimits(c.older, c.idle, c.def)
		if err != nil || o != c.wo || i != c.wi {
			t.Errorf("%q %q: %v %v %v", c.older, c.idle, o, i, err)
		}
	}
	accept := []struct {
		older, idle string
		wo, wi      time.Duration
	}{
		{"2h", "30m", 2 * time.Hour, 30 * time.Minute},
		{"3h", "45m", 3 * time.Hour, 45 * time.Minute},
		{"120m", "1800s", 2 * time.Hour, 30 * time.Minute},
		{"0", "30m", 0, 30 * time.Minute},
		{"2h", "0s", 2 * time.Hour, 0},
		{"0", "0", 0, 0},
	}
	for _, c := range accept {
		o, i, err := ReapLimits(c.older, c.idle, 0)
		if err != nil || o != c.wo || i != c.wi {
			t.Errorf("%q %q should be valid: %v %v %v", c.older, c.idle, o, i, err)
		}
	}
	for _, c := range [][2]string{{"1h59m", "30m"}, {"-1h", "30m"}, {"1ns", "30m"}, {"2h", "29m59s"}, {"2h", "10m"}, {"2h", "-1m"}, {"1s", "1s"}, {"x", "30m"}, {"2h", "30"}} {
		if _, _, err := ReapLimits(c[0], c[1], 0); err == nil {
			t.Errorf("%q %q should be rejected", c[0], c[1])
		}
	}
	const want = "older must be 0 (ignore age) or at least 2h, and idle must be 0 (ignore idle time) or at least 30m (got older=1h, idle=30m); orphan instances with a broken pipe are always reaped"
	if _, _, err := ReapLimits("1h", "30m", 0); err == nil || err.Error() != want {
		t.Errorf("error text: %v", err)
	}
	// The idle mark in list and the tray, the default idle threshold of reap and its lower limit are the same value
	if IdleThreshold != ReapMinIdle.Milliseconds() {
		t.Errorf("the idle mark of %d ms differs from the reap limit %v", IdleThreshold, ReapMinIdle)
	}
}

// Orphan instances with a broken pipe are reaped at any time whatever the thresholds; instances in use (registered or
// not) are not reaped even with the smallest thresholds.
func TestReapSelectOrphanAndFloor(t *testing.T) {
	now := int64(10 * 3600_000)
	older, idle := ReapMinOlder.Milliseconds(), ReapMinIdle.Milliseconds()
	cands := []ReapCand{
		{Port: 9533, Registered: true, StartedAt: now - 60_000, Orphan: true},  // just started, but the pipe is broken
		{Port: 9534, Registered: true, StartedAt: now - 60_000, IdleMS: 0},     // in use
		{Port: 9535, Registered: true, StartedAt: now - 60_000, IdleMS: idle},  // idle for 30 minutes
		{Port: 9536, Registered: true, StartedAt: now - older - 1},             // started more than 2 hours ago
		{Port: 9537, Registered: false, StartedAt: now - 60_000, IdleMS: 1000}, // unregistered, in use
	}
	reasons := func(ps []ReapPick) map[int]string {
		m := map[int]string{}
		for _, p := range ps {
			m[p.Port] = p.Reason
		}
		return m
	}
	got := reasons(ReapSelect(cands, now, older, idle))
	if len(got) != 3 || got[9533] != "pipe broken (orphan)" || got[9535] == "" || got[9536] == "" {
		t.Errorf("reap plan %v", got)
	}
}

// Release matches port, PID and creation time: after the port is reused, a release request of the old instance cannot
// release the lock of the new one; without a holder it is also an error.
func TestReleaseMatchesInstanceIdentity(t *testing.T) {
	s := NewState()
	if _, err := s.Release("rec", 9534, 1, 11); err == nil {
		t.Fatal("releasing without a holder should be an error")
	}
	h := Holder{Port: 9534, PID: 2, Created: 22, Units: 1}
	s.AcquireUnits("rec", h, 1000, 2)
	if _, err := s.Release("rec", 9534, 1, 11); err == nil {
		t.Fatal("an old instance on the same port must not release the lock of the new one")
	}
	if units, err := s.Release("rec", 9534, 2, 22); err != nil || units != 1 {
		t.Fatalf("%d %v", units, err)
	}
}

// DropInstance releases all locks of an instance and removes it from the queues, leaving other instances alone.
func TestDropInstance(t *testing.T) {
	s := NewState()
	a := Holder{Port: 9534, PID: 1, Created: 11, Units: 1}
	b := Holder{Port: 9535, PID: 2, Created: 22, Units: 2}
	s.AcquireUnits("rec", a, 1000, 2)
	s.AcquireUnits("site-65", a, 1000, 1)
	s.AcquireUnits("rec", b, 1001, 2) // queued
	if !s.DropInstance(9535, 2, 22) || len(s.Locks["rec"].Queue) != 0 {
		t.Fatalf("the queued entry should be removed: %+v", s.Locks["rec"])
	}
	if !s.DropInstance(9534, 1, 11) || len(s.Locks["rec"].Holders) != 0 || len(s.Locks["site-65"].Holders) != 0 {
		t.Fatalf("all held locks should be released: %+v", s.Locks)
	}
	if s.DropInstance(9534, 1, 11) {
		t.Fatal("nothing to release should not count as a change")
	}
}
