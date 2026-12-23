package serve

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/bugstan/wingrid/internal/alloc"
	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/instance"
	"github.com/bugstan/wingrid/internal/layout"
)

func isDone(m *allocMember) bool {
	select {
	case <-m.done:
		return true
	default:
		return false
	}
}

func TestValidNeed(t *testing.T) {
	if n, err := validNeed("", 0, 0); err != nil || n.N != 1 {
		t.Fatal(n, err)
	}
	if _, err := validNeed("", 2, 0); err == nil {
		t.Fatal("a group size needs a group name")
	}
	if _, err := validNeed("g", instance.MaxPorts+1, 0); err == nil {
		t.Fatal("group size exceeds the port pool")
	}
	if _, err := validNeed("g", 2, -1); err == nil {
		t.Fatal("the refresh rate cannot be negative")
	}
	if n, err := validNeed("g", 2, 120); err != nil || n != (alloc.Need{N: 2, MinHz: 120}) {
		t.Fatal(n, err)
	}
}

func TestAllocQueueGroup(t *testing.T) {
	q := newAllocQueue()
	now := time.Unix(1000, 0)
	need := alloc.Need{N: 2, MinHz: 120}
	a, err := q.join("rec", "A", need, now)
	if err != nil {
		t.Fatal(err)
	}
	// A single request and a group do not affect each other
	other, _ := q.join("", "X", alloc.Need{N: 1}, now)
	// A member with different parameters is rejected
	if _, err := q.join("rec", "B", alloc.Need{N: 2}, now); err == nil || !strings.Contains(err.Error(), "disagree") {
		t.Fatal(err)
	}
	ok := func([]alloc.Req) alloc.Plan { return alloc.Plan{} }
	var seen []alloc.Req
	q.step(now, func(alloc.Need) string { return "" }, func(r []alloc.Req) alloc.Plan { seen = r; return ok(r) }, []int{1, 2, 3})
	if len(seen) != 2 || seen[0].Ready || !seen[1].Ready {
		t.Fatalf("must not be Ready before all members have arrived: %+v", seen)
	}
	b, _ := q.join("rec", "B", need, now)
	if _, err := q.join("rec", "C", need, now); err == nil {
		t.Fatal("a full group should reject")
	}
	q.step(now, func(alloc.Need) string { return "" }, func(r []alloc.Req) alloc.Plan {
		if !r[0].Ready {
			t.Fatalf("should be Ready once all have arrived: %+v", r)
		}
		return alloc.Plan{Grants: map[uint64][]geom.Slot{r[0].ID: {{No: 4}, {No: 6}}}}
	}, []int{9633, 9634, 9635})
	if !isDone(a) || !isDone(b) || a.err != nil || a.slot.No != 4 || b.slot.No != 6 || a.port != 9633 || b.port != 9634 {
		t.Fatalf("the group should be allocated at once: %+v %+v", a, b)
	}
	if p := q.pendingSlots(); p[4] != 9633 || p[6] != 9634 {
		t.Fatalf("pending: %v", p)
	}
	q.release(4)
	if p := q.pendingSlots(); len(p) != 1 {
		t.Fatalf("release: %v", p)
	}
	// After the allocation a late member with the same name gets an error
	if _, err := q.join("rec", "D", need, now); err == nil || !strings.Contains(err.Error(), "already allocated") {
		t.Fatal(err)
	}
	if isDone(other) || len(q.view(now)) != 1 {
		t.Fatal("the single request should still be waiting")
	}
}

func TestAllocQueueLeaveFailsGroup(t *testing.T) {
	q := newAllocQueue()
	now := time.Unix(1000, 0)
	need := alloc.Need{N: 2}
	a, _ := q.join("g", "A", need, now)
	b, _ := q.join("g", "B", need, now)
	if q.leave(a, errors.New("timed out"), now) {
		t.Fatal("it was not allocated")
	}
	if !isDone(b) || b.err == nil || !strings.Contains(b.err.Error(), "group member A withdrew") {
		t.Fatalf("the other members should fail too: %v", b.err)
	}
	if _, err := q.join("g", "C", need, now); err == nil {
		t.Fatal("the name of a failed group should reject late members")
	}
	// The name can be reused once the tombstone has expired
	if _, err := q.join("g", "C", need, now.Add(allocTombKeep+time.Second)); err != nil {
		t.Fatal(err)
	}
}

func TestAllocQueueImpossible(t *testing.T) {
	q := newAllocQueue()
	now := time.Unix(1000, 0)
	bad := func(alloc.Need) string { return "no connected monitor can satisfy the request" }
	good := func(alloc.Need) string { return "" }
	none := func([]alloc.Req) alloc.Plan { return alloc.Plan{Waiting: map[uint64]string{}} }
	// Fails the first check: an error at once, and late members of the group get the same error at once
	a, _ := q.join("g", "A", alloc.Need{N: 2, MinHz: 120}, now)
	q.step(now, bad, none, nil)
	if !isDone(a) || a.err == nil || !strings.Contains(a.err.Error(), "no connected monitor") {
		t.Fatalf("should fail at once: %v", a.err)
	}
	if _, err := q.join("g", "B", alloc.Need{N: 2, MinHz: 120}, now); err == nil || !strings.Contains(err.Error(), "no connected monitor") {
		t.Fatal(err)
	}
	// Becomes impossible while waiting: no error during the grace period, and it keeps waiting if the condition recovers; an error only when it lasts longer
	s, _ := q.join("", "S", alloc.Need{N: 1, MinHz: 120}, now)
	q.step(now, good, none, nil)
	q.step(now.Add(time.Second), bad, none, nil)
	q.step(now.Add(2*time.Second), good, none, nil)
	q.step(now.Add(3*time.Second), bad, none, nil)
	if isDone(s) {
		t.Fatal("must not fail during the grace period")
	}
	q.step(now.Add(3*time.Second+allocImpossibleGrace), bad, none, nil)
	if !isDone(s) || !strings.Contains(s.err.Error(), "monitors changed while waiting") {
		t.Fatalf("should fail after the grace period: %v", s.err)
	}
}

func TestQueueText(t *testing.T) {
	s := QueueText(QueueView{Position: 1, Group: "rec-1", Size: 2, Arrived: 2, MinHz: 120, Owners: []string{"a", "b"}, WaitedMS: 3500, Reason: "waiting for a free slot on DISPLAY9 (1 free, 2 needed)"})
	for _, w := range []string{"Queue position 1", "2 instances on the same monitor", "≥120 Hz", "group rec-1: 2/2 arrived", "waited 3 s", "DISPLAY9"} {
		if !strings.Contains(s, w) {
			t.Errorf("missing %q: %s", w, s)
		}
	}
}

func TestSlotWaiters(t *testing.T) {
	now := time.UnixMilli(100_000)
	w := SlotWaiters([]QueueView{{Owners: []string{"record-original-1", "record-ours-1"}, WaitedMS: 2000}}, now)
	if len(w) != 2 || w[1].Owner != "record-ours-1" || w[0].At != 98_000 {
		t.Fatalf("%+v", w)
	}
}

// Instance A is in slot 9 on the primary monitor, 1 to 7 all have registered instances, and slot 8 was just allocated to the waiting request B (pending, instance not registered).
// When the primary monitor is yielded (or its open record becomes invalid), A must not be moved into slot 8 and can only wait; the overlap between the registration of B and the release of pending does not count as occupied.
func TestPendingReservedBlocksEvacuation(t *testing.T) {
	var slots []geom.Slot
	for no := 1; no <= 12; no++ {
		dev := "DISPLAY1"
		switch {
		case no >= 9:
			dev = "DISPLAY5"
		case no >= 5:
			dev = "DISPLAY9"
		}
		slots = append(slots, geom.Slot{No: no, Device: dev, Rect: geom.Rect{X: no * 700, W: 637, H: 1392}})
	}
	insts := map[int]int{9541: 9}
	for no := 1; no <= 7; no++ {
		insts[9532+no] = no
	}
	pending := map[int]int{8: 9540}
	moves, waiting := layout.PlanEvacuation(slots, []string{"DISPLAY5"}, insts, nil, pendingReserved(pending, insts))
	if len(moves) != 0 || len(waiting) != 1 || waiting[0] != 9541 {
		t.Fatalf("A must not be moved into slot 8, which was allocated to B: moves=%v waiting=%v", moves, waiting)
	}
	// B is now registered in slot 8 with port 9540: pending is B itself and does not count again
	insts[9540] = 8
	if r := pendingReserved(pending, insts); len(r) != 0 {
		t.Fatalf("the overlap with pending after registration must not count as hard-occupied: %v", r)
	}
	// With a different port (the pending entry of slot 8 belongs to another port) it still counts as occupied
	if r := pendingReserved(map[int]int{8: 9550}, insts); !r[8] {
		t.Fatalf("pending of another port should count as hard-occupied: %v", r)
	}
}

// Fixed scope: different callers (local requests and service leases) with the same group name form one group; the name cannot be reused within 10 minutes of the allocation, but can be after that.
func TestAllocGroupSharedAcrossCallers(t *testing.T) {
	q := newAllocQueue()
	now := time.Unix(1000, 0)
	need := alloc.Need{N: 2}
	a, _ := q.join("record-1-0123456789ab", "local request", need, now)
	b, err := q.join("record-1-0123456789ab", "recording session", need, now)
	if err != nil || len(q.view(now)) != 1 || q.view(now)[0].Arrived != 2 {
		t.Fatalf("the same group name should form one group: %v %+v", err, q.view(now))
	}
	q.step(now, func(alloc.Need) string { return "" }, func(r []alloc.Req) alloc.Plan {
		return alloc.Plan{Grants: map[uint64][]geom.Slot{r[0].ID: {{No: 1}, {No: 2}}}}
	}, []int{9533, 9534})
	if !isDone(a) || !isDone(b) || a.err != nil || b.err != nil {
		t.Fatal("the group should be allocated at once")
	}
	if _, err := q.join("record-1-0123456789ab", "late", need, now.Add(allocTombKeep-time.Second)); err == nil {
		t.Fatal("the group name must not be reusable within 10 minutes")
	}
	if _, err := q.join("record-1-0123456789ab", "new group", need, now.Add(allocTombKeep+time.Second)); err != nil {
		t.Fatalf("should be reusable after 10 minutes: %v", err)
	}
}

// When the left and right monitors both qualify and have the same number of free slots, the target monitor of the anti-starvation reservation must not switch back and forth with the order in which slots become free,
// otherwise the slots a group request reserved for itself are taken by a later single request when the target changes, and the group never completes until it times out.
func TestAllocTargetStableOnTie(t *testing.T) {
	mons := []alloc.Monitor{
		{Monitor: geom.Monitor{Device: "DISPLAY1", RefreshHz: 120}, Slots: 4, AllSlots: 4},
		{Monitor: geom.Monitor{Device: "DISPLAY9", RefreshHz: 120}, Slots: 4, AllSlots: 4},
	}
	slot := func(no int) geom.Slot {
		if no <= 4 {
			return geom.Slot{No: no, Device: "DISPLAY1"}
		}
		return geom.Slot{No: no, Device: "DISPLAY9"}
	}
	q := newAllocQueue()
	now := time.Unix(1000, 0)
	round := func(free ...int) {
		var fs []geom.Slot
		for _, no := range free {
			fs = append(fs, slot(no))
		}
		// Remove allocated (pending) ports from the free ports, as allocPass does
		busy := map[int]bool{}
		for _, p := range q.pendingSlots() {
			busy[p] = true
		}
		var ports []int
		for _, p := range []int{9533, 9534, 9535, 9536} {
			if !busy[p] {
				ports = append(ports, p)
			}
		}
		q.step(now, func(alloc.Need) string { return "" },
			func(r []alloc.Req) alloc.Plan { return alloc.Schedule(r, fs, mons, len(ports)) }, ports)
	}
	need := alloc.Need{N: 2, MinHz: 120}
	a, _ := q.join("rec", "A", need, now)
	b, _ := q.join("rec", "B", need, now)
	x, _ := q.join("", "X", alloc.Need{N: 1}, now)
	// Round 1: only slot 5 on the right monitor is free; the group reserves it with the right monitor as its target, and X has no slot to slip into
	round(5)
	if isDone(a) || isDone(x) {
		t.Fatalf("round 1 must not allocate: A=%v X=%v", isDone(a), isDone(x))
	}
	// Round 2: slot 1 on the left monitor is free too, one free slot on each (a tie): the target stays the right monitor and X slips into slot 1 on the left one
	round(1, 5)
	if !isDone(x) || x.err != nil || x.slot.No != 1 {
		t.Fatalf("the target must not switch on a tie and X should slip into slot 1: done=%v slot=%d err=%v", isDone(x), x.slot.No, x.err)
	}
	// Round 3: slot 6 on the right monitor becomes free and completes the group there
	round(5, 6)
	if !isDone(a) || !isDone(b) || a.err != nil || a.slot.Device != b.slot.Device {
		t.Fatalf("the group should complete on the right monitor: A done=%v slot=%+v err=%v; B slot=%+v", isDone(a), a.slot, a.err, b.slot)
	}
}
