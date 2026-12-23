package layout

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/bugstan/wingrid/internal/geom"
)

// Three secondary monitors: DISPLAY2 landscape with 3 slots (1 to 3), DISPLAY3 landscape with 3 slots (4 to 6),
// DISPLAY4 portrait with 1 slot (7).
func testSlots() []geom.Slot {
	mk := func(no int, dev string, x int) geom.Slot {
		return geom.Slot{No: no, Device: dev, Rect: geom.Rect{X: x, Y: 0, W: 800, H: 1400}}
	}
	return []geom.Slot{
		mk(1, "DISPLAY2", 0), mk(2, "DISPLAY2", 800), mk(3, "DISPLAY2", 1600),
		mk(4, "DISPLAY3", 2400), mk(5, "DISPLAY3", 3200), mk(6, "DISPLAY3", 4000),
		mk(7, "DISPLAY4", 4800),
	}
}

func nos(slots []geom.Slot) []int {
	out := []int{}
	for _, s := range slots {
		out = append(out, s.No)
	}
	return out
}

func TestFilterYielded(t *testing.T) {
	cases := []struct {
		name    string
		yielded []string
		want    []int
	}{
		{"nothing yielded", nil, []int{1, 2, 3, 4, 5, 6, 7}},
		{"one yielded", []string{"DISPLAY3"}, []int{1, 2, 3, 7}},
		{"two yielded", []string{"DISPLAY2", "DISPLAY4"}, []int{4, 5, 6}},
		{"all yielded", []string{"DISPLAY2", "DISPLAY3", "DISPLAY4"}, []int{}},
		{"a missing monitor yielded", []string{"DISPLAY9"}, []int{1, 2, 3, 4, 5, 6, 7}},
	}
	for _, c := range cases {
		if got := nos(FilterYielded(testSlots(), c.yielded)); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
	if got := FilterYielded(nil, []string{"DISPLAY2"}); len(got) != 0 {
		t.Errorf("no slots: got %v", got)
	}
}

func TestPlanEvacuation(t *testing.T) {
	cases := []struct {
		name      string
		yielded   []string
		inst      map[int]int
		occupied  map[int]bool
		reserved  map[int]bool
		wantMoves map[int]int
		wantWait  []int
	}{
		{
			name: "a slot allocated to a waiting request is reserved and cannot be a target", yielded: []string{"DISPLAY2"},
			inst:      map[int]int{9533: 1, 9534: 4, 9535: 5, 9536: 6},
			reserved:  map[int]bool{7: true},
			wantMoves: map[int]int{},
			wantWait:  []int{9533},
		},
		{
			name: "reserved wins over an ordinary window: a free slot with an ordinary window is still usable", yielded: []string{"DISPLAY2"},
			inst:      map[int]int{9533: 1, 9534: 2},
			occupied:  map[int]bool{4: true, 5: true},
			reserved:  map[int]bool{6: true, 7: true, 3: false},
			wantMoves: map[int]int{9533: 4, 9534: 5},
		},
		{
			name: "nothing yielded", inst: map[int]int{9533: 1, 9534: 4},
			wantMoves: map[int]int{},
		},
		{
			name: "assigned in order of number, skipping slots held by instances and occupied slots", yielded: []string{"DISPLAY2"},
			inst:      map[int]int{9533: 2, 9534: 1, 9535: 4},
			occupied:  map[int]bool{5: true},
			wantMoves: map[int]int{9534: 6, 9533: 7}, // 9534 in slot 1 chooses first
		},
		{
			name: "more instances than free slots, the rest wait", yielded: []string{"DISPLAY2"},
			inst:      map[int]int{9533: 1, 9534: 2, 9535: 3, 9536: 4, 9537: 5},
			occupied:  map[int]bool{7: true},
			wantMoves: map[int]int{9533: 6, 9534: 7},
			wantWait:  []int{9535},
		},
		{
			name: "all yielded, all wait", yielded: []string{"DISPLAY2", "DISPLAY3", "DISPLAY4"},
			inst:      map[int]int{9535: 7, 9533: 3, 9534: 3},
			wantMoves: map[int]int{},
			wantWait:  []int{9533, 9534, 9535}, // by port within the same slot
		},
		{
			name: "instances without a slot or in a missing slot stay", yielded: []string{"DISPLAY3"},
			inst:      map[int]int{9533: 0, 9534: 42, 9535: 4},
			wantMoves: map[int]int{9535: 1},
		},
		{
			name: "no instance on the yielded monitor", yielded: []string{"DISPLAY4"},
			inst:      map[int]int{9533: 1},
			wantMoves: map[int]int{},
		},
		{
			name: "no instances", yielded: []string{"DISPLAY2"},
			wantMoves: map[int]int{},
		},
	}
	for _, c := range cases {
		moves, wait := PlanEvacuation(testSlots(), c.yielded, c.inst, c.occupied, c.reserved)
		if !reflect.DeepEqual(moves, c.wantMoves) || !reflect.DeepEqual(wait, c.wantWait) {
			t.Errorf("%s: got moves=%v waiting=%v, want %v %v", c.name, moves, wait, c.wantMoves, c.wantWait)
		}
	}
}

func TestRelayout(t *testing.T) {
	old := testSlots()
	// Fewer slots: DISPLAY3 unplugged, DISPLAY4 now has 2 slots, renumbered 4 and 5
	fewer := append([]geom.Slot{}, old[:3]...)
	fewer = append(fewer,
		geom.Slot{No: 4, Device: "DISPLAY4", Rect: geom.Rect{X: 4800, Y: 0, W: 800, H: 700}},
		geom.Slot{No: 5, Device: "DISPLAY4", Rect: geom.Rect{X: 4800, Y: 700, W: 800, H: 700}},
	)
	// Resolution change: the slot rectangles of DISPLAY2 changed, the numbers did not
	resized := testSlots()
	for i := range 3 {
		resized[i].Rect.W = 900
		resized[i].Rect.X = i * 900
	}
	cases := []struct {
		name      string
		newSlots  []geom.Slot
		inst      map[int]int
		occupied  map[int]bool
		reserved  map[int]bool
		wantMoves map[int]int
		wantWait  []int
	}{
		{
			name: "a slot allocated to a waiting request is not given to an instance being relaid out", newSlots: fewer,
			inst:      map[int]int{9533: 1, 9534: 2, 9535: 6},
			reserved:  map[int]bool{3: true, 4: true},
			wantMoves: map[int]int{9535: 5},
		},
		{
			name: "wait when all free slots are reserved", newSlots: fewer,
			inst:      map[int]int{9533: 1, 9534: 6},
			reserved:  map[int]bool{2: true, 3: true, 4: true, 5: true},
			wantMoves: map[int]int{},
			wantWait:  []int{9534},
		},
		{
			name: "unchanged slots, all stay", newSlots: old,
			inst:      map[int]int{9533: 1, 9534: 5},
			wantMoves: map[int]int{},
		},
		{
			name: "fewer slots: existing ones stay, the others move up", newSlots: fewer,
			inst:      map[int]int{9533: 2, 9534: 4, 9535: 6, 9536: 7},
			wantMoves: map[int]int{9534: 1, 9535: 3, 9536: 4},
		},
		{
			name: "fewer slots and more instances than slots", newSlots: fewer,
			inst:      map[int]int{9533: 1, 9534: 2, 9535: 3, 9536: 4, 9537: 5, 9538: 6, 9539: 7},
			wantMoves: map[int]int{9536: 4, 9537: 5},
			wantWait:  []int{9538, 9539},
		},
		{
			name: "a slot with a changed rectangle does not count as existing, assigned again by number", newSlots: resized,
			inst:      map[int]int{9533: 3, 9534: 5},
			occupied:  map[int]bool{1: true},
			wantMoves: map[int]int{9533: 2},
		},
		{
			name: "an ordinary window on top does not cause a move", newSlots: old,
			inst:      map[int]int{9533: 1, 9534: 2},
			occupied:  map[int]bool{1: true},
			wantMoves: map[int]int{},
		},
		{
			name: "no new slots (all yielded or no secondary monitor), all wait", newSlots: nil,
			inst:      map[int]int{9534: 2, 9533: 5},
			wantMoves: map[int]int{},
			wantWait:  []int{9534, 9533},
		},
		{
			name: "an instance without a slot is assigned last", newSlots: old,
			inst:      map[int]int{9533: 0, 9534: 1, 9535: 2},
			occupied:  map[int]bool{3: true, 4: true, 5: true, 6: true},
			wantMoves: map[int]int{9533: 7},
		},
		{
			name: "two instances registered in the same slot, only the lower port stays", newSlots: old,
			inst:      map[int]int{9534: 3, 9533: 3},
			wantMoves: map[int]int{9534: 1},
		},
		{
			name: "monitors swapped numbers: the same number on another device does not count as existing", newSlots: []geom.Slot{{No: 1, Device: "DISPLAY3", Rect: old[0].Rect}},
			inst:      map[int]int{9533: 1},
			wantMoves: map[int]int{9533: 1},
		},
	}
	for _, c := range cases {
		moves, wait := Relayout(old, c.newSlots, c.inst, c.occupied, c.reserved)
		if !reflect.DeepEqual(moves, c.wantMoves) || !reflect.DeepEqual(wait, c.wantWait) {
			t.Errorf("%s: got moves=%v waiting=%v, want %v %v", c.name, moves, wait, c.wantMoves, c.wantWait)
		}
	}
}

func TestEffectiveYielded(t *testing.T) {
	pri := geom.Monitor{Device: "DISPLAY5", Primary: true, ID: `AOC2702\5&1&0&UID1`}
	mons := []geom.Monitor{pri, {Device: "DISPLAY9", ID: `PDA0001\5&2&0&UID2`}, {Device: "DISPLAY1", TargetRead: true}}
	key := pri.PrimaryKey()
	cases := []struct {
		yielded, open, want []string
	}{
		{nil, nil, []string{"DISPLAY5"}},                                          // primary yielded by default
		{[]string{mons[1].PrimaryKey()}, nil, []string{"DISPLAY9", "DISPLAY5"}},   // explicitly yielded plus the primary monitor
		{[]string{"DISPLAY9@" + `PDA0001\5&9&0&UID9`}, nil, []string{"DISPLAY5"}}, // a yield record of another monitor with the same DISPLAYn does not count
		{nil, []string{key}, nil},                                                 // primary opened by reclaim
		{[]string{mons[2].PrimaryKey()}, []string{key}, []string{"DISPLAY1"}},     // primary open, right one yielded (target information read but no device instance, matched by the full key)
		{nil, []string{mons[1].PrimaryKey()}, []string{"DISPLAY5"}},               // an open record is valid only for the primary monitor
		{[]string{key}, nil, []string{"DISPLAY5"}},                                // no duplicates
		{nil, []string{"DISPLAY5"}, []string{"DISPLAY5"}},                         // a record with only a device name and no identity does not count as open
	}
	for _, c := range cases {
		got := EffectiveYielded(mons, c.yielded, c.open)
		if fmt.Sprint(got) != fmt.Sprint(c.want) {
			t.Errorf("%v %v → %v, want %v", c.yielded, c.open, got, c.want)
		}
	}
}

// The open record is bound to the monitor that was primary when it was opened: another physical monitor that gets the
// same DISPLAYn after docking / replugging and becomes primary is still yielded by default; when that monitor stops
// being primary (even if it becomes primary again), PrunePrimaryOpen invalidates the record.
func TestPrimaryOpenBoundToMonitor(t *testing.T) {
	a := geom.Monitor{Device: "DISPLAY5", Primary: true, ID: `AOC2702\5&1&0&UID1`}
	b := geom.Monitor{Device: "DISPLAY5", Primary: true, ID: `DEL4321\5&9&0&UID7`} // another monitor got DISPLAY5 after docking
	other := geom.Monitor{Device: "DISPLAY1", ID: `AUO1234\4&3&0&UID3`}
	_, open := ApplyYield(nil, nil, a, true, false) // reclaim the primary monitor on desk A
	if len(EffectiveYielded([]geom.Monitor{a, other}, nil, open)) != 0 {
		t.Fatalf("primary monitor A should be usable after opening: %v", open)
	}
	if got := EffectiveYielded([]geom.Monitor{b, other}, nil, open); fmt.Sprint(got) != "[DISPLAY5]" {
		t.Errorf("another primary monitor that is also DISPLAY5 was not reclaimed and should be yielded by default, got %v", got)
	}
	if got := PrunePrimaryOpen([]geom.Monitor{b, other}, open); len(got) != 0 {
		t.Errorf("the open record should become invalid once another monitor is primary, got %v", got)
	}
	// Another monitor becomes primary: the record is invalid; after changing back the monitor is still yielded by default
	aNot, otherPri := a, other
	aNot.Primary, otherPri.Primary = false, true
	open = PrunePrimaryOpen([]geom.Monitor{aNot, otherPri}, open)
	if len(open) != 0 {
		t.Fatalf("the record should become invalid when A stops being primary, got %v", open)
	}
	if got := EffectiveYielded([]geom.Monitor{a, other}, nil, open); fmt.Sprint(got) != "[DISPLAY5]" {
		t.Errorf("should be yielded by default after becoming primary again, got %v", got)
	}
	// Kept while the primary monitor is unchanged; not invalidated when no monitors can be enumerated
	_, open = ApplyYield(nil, nil, a, true, false)
	if got := PrunePrimaryOpen([]geom.Monitor{a, other}, open); fmt.Sprint(got) != fmt.Sprint(open) {
		t.Errorf("should be kept while the primary monitor is unchanged, got %v", got)
	}
	if got := PrunePrimaryOpen(nil, open); fmt.Sprint(got) != fmt.Sprint(open) {
		t.Errorf("should not become invalid without monitors, got %v", got)
	}
}

// One failure to read the monitor identity (the secure desktop is in the foreground while the session is locked,
// QueryDisplayConfig fails while the display mode is changing) does not invalidate the open record of the primary
// monitor, which stays open meanwhile. Once the identity is read again it is checked as usual, and only a real change
// invalidates the record.
func TestPrimaryOpenSurvivesUnreadIdentity(t *testing.T) {
	a := geom.Monitor{Device: "DISPLAY5", Primary: true, ID: `AOC2702\5&1&0&UID1`, Vendor: "AOC", Name: "M27Q100", SizeInch: 27, Adapter: "NVIDIA", TargetRead: true}
	other := geom.Monitor{Device: "DISPLAY1", ID: `AUO1234\4&3&0&UID3`, TargetRead: true}
	_, open := ApplyYield(nil, nil, a, true, false)
	unread := geom.Monitor{Device: "DISPLAY5", Primary: true, Adapter: "NVIDIA"} // the same monitor, but this time only the device name and adapter were read
	if unread.IdentityKnown() || unread.PrimaryKey() == a.PrimaryKey() {
		t.Fatalf("an unread identity should be reported as unknown with a different fallback key: %q", unread.PrimaryKey())
	}
	for i := range 3 { // the periodic check every 3 seconds fails to read it several times in a row
		if got := PrunePrimaryOpen([]geom.Monitor{unread, other}, open); fmt.Sprint(got) != fmt.Sprint(open) {
			t.Fatalf("unread identity %d must not invalidate the open record, got %v", i+1, got)
		}
		if got := EffectiveYielded([]geom.Monitor{unread, other}, nil, open); len(got) != 0 {
			t.Fatalf("the primary monitor should stay open while its identity cannot be read, got %v", got)
		}
	}
	// Still the same monitor once it can be read again: kept
	if got := PrunePrimaryOpen([]geom.Monitor{a, other}, open); fmt.Sprint(got) != fmt.Sprint(open) {
		t.Fatalf("should be kept for the same primary monitor after recovery, got %v", got)
	}
	// No open record with this device name while the identity cannot be read: still yielded by default
	if got := EffectiveYielded([]geom.Monitor{unread, other}, nil, []string{"DISPLAY1@x"}); fmt.Sprint(got) != "[DISPLAY5]" {
		t.Errorf("should be yielded by default without an open record of the same name, got %v", got)
	}
	// No primary monitor found (enumeration half done): not invalidated
	aNot := a
	aNot.Primary = false
	if got := PrunePrimaryOpen([]geom.Monitor{aNot, other}, open); fmt.Sprint(got) != fmt.Sprint(open) {
		t.Errorf("should not become invalid without a primary monitor, got %v", got)
	}
}

// The records of yield / reclaim match the rules by which they take effect: with the primary monitor yielded by default
// the open record decides (EffectiveYielded), otherwise (development instance with WINGRID_SLOTS) only explicit yields
// count. In both modes yield / reclaim of the primary monitor must really change whether it gets slots.
func TestApplyYieldTakesEffect(t *testing.T) {
	mons := []geom.Monitor{{Device: "DISPLAY5", Primary: true, ID: `AOC2702\5&1&0&UID1`}, {Device: "DISPLAY9", TargetRead: true}}
	byDev := map[string]geom.Monitor{"DISPLAY5": mons[0], "DISPLAY9": mons[1]}
	effective := func(primaryDefault bool, yielded, open []string) []string {
		if primaryDefault {
			return EffectiveYielded(mons, yielded, open)
		}
		return YieldedDevices(mons, yielded)
	}
	for _, primaryDefault := range []bool{true, false} {
		var yielded, open []string
		apply := func(dev string, yield bool) []string {
			yielded, open = ApplyYield(yielded, open, byDev[dev], primaryDefault, yield)
			return effective(primaryDefault, yielded, open)
		}
		steps := []struct {
			dev   string
			yield bool
			want  bool // whether the monitor gets no slots after the step
		}{
			{"DISPLAY5", true, true}, {"DISPLAY5", false, false}, {"DISPLAY5", true, true},
			{"DISPLAY9", true, true}, {"DISPLAY9", false, false}, {"DISPLAY5", false, false},
		}
		for i, st := range steps {
			eff := apply(st.dev, st.yield)
			if got := isYielded(st.dev, eff); got != st.want {
				t.Errorf("primaryDefault=%v step %d %s yield=%v: no slots=%v, want %v (yielded %v open %v)",
					primaryDefault, i+1, st.dev, st.yield, got, st.want, yielded, open)
			}
		}
	}
	// With the primary monitor yielded by default only the open list changes for it, otherwise only the yield list; the
	// arguments are not changed
	key := mons[0].PrimaryKey()
	y, o := []string{"DISPLAY9@"}, []string{key}
	ny, no := ApplyYield(y, o, mons[0], true, true)
	if fmt.Sprint(ny, no) != "[DISPLAY9@] []" || fmt.Sprint(y, o) != fmt.Sprint([]string{"DISPLAY9@"}, []string{key}) {
		t.Errorf("default yield mode: %v %v (arguments %v %v)", ny, no, y, o)
	}
	ny, no = ApplyYield(y, o, mons[0], false, true)
	if fmt.Sprint(ny, no) != fmt.Sprint([]string{"DISPLAY9@", key}, []string{key}) {
		t.Errorf("fixed slots mode: %v %v", ny, no)
	}
	// From fixed slots back to the default mode: a reclaim of an explicitly yielded primary monitor also removes it
	// from the yield list and opens it; the old open record is not kept
	ny, no = ApplyYield([]string{key}, []string{"DISPLAY5@old"}, mons[0], true, false)
	if fmt.Sprint(ny, no) != fmt.Sprint([]string{}, []string{key}) || len(EffectiveYielded(mons, ny, no)) != 0 {
		t.Errorf("back in the default mode: %v %v", ny, no)
	}
}

// Yield records follow the identity of the monitor. After docking / replugging renumbers DISPLAYn (the yielded monitor
// goes from DISPLAY2 to DISPLAY3 and another one gets DISPLAY2), the original monitor stays yielded, not the one that
// got the old number.
func TestYieldFollowsMonitorIdentity(t *testing.T) {
	pri := geom.Monitor{Device: "DISPLAY1", Primary: true, ID: `AUO0001\4&1&0&UID1`, TargetRead: true}
	a := geom.Monitor{Device: "DISPLAY2", ID: `AOC2702\5&1&0&UID2`, TargetRead: true}
	b := geom.Monitor{Device: "DISPLAY3", ID: `DEL4100\5&2&0&UID3`, TargetRead: true}
	_, open := ApplyYield(nil, nil, pri, true, false) // open the primary monitor, to look only at the secondary ones
	yielded, open := ApplyYield(nil, open, a, true, true)
	if got := EffectiveYielded([]geom.Monitor{pri, a, b}, yielded, open); fmt.Sprint(got) != "[DISPLAY2]" {
		t.Fatalf("before renumbering: %v, want [DISPLAY2]", got)
	}
	a2, b2 := a, b
	a2.Device, b2.Device = "DISPLAY3", "DISPLAY2"
	if got := EffectiveYielded([]geom.Monitor{pri, a2, b2}, yielded, open); fmt.Sprint(got) != "[DISPLAY3]" {
		t.Errorf("yielded %v after renumbering, want the original monitor (now DISPLAY3)", got)
	}
	// Without state, a monitor with an unread identity is not matched by the old device name in the record (YieldMemo
	// keeps the last result); a record with only a device name and no identity means no monitor
	unread := geom.Monitor{Device: "DISPLAY2"}
	if got := EffectiveYielded([]geom.Monitor{pri, unread}, yielded, open); len(got) != 0 {
		t.Errorf("unread identity: %v, want no match by the old device name DISPLAY2", got)
	}
	if got := EffectiveYielded([]geom.Monitor{pri, a2, unread}, []string{"DISPLAY3", "DISPLAY2"}, open); len(got) != 0 {
		t.Errorf("records with only a device name: %v, want nothing yielded", got)
	}
	// Reclaim finds the record of the same monitor by identity
	yielded, open = ApplyYield(yielded, open, a2, true, false)
	if got := EffectiveYielded([]geom.Monitor{pri, a2, b2}, yielded, open); len(got) != 0 {
		t.Errorf("still yielded after reclaim: %v (records %v)", got, yielded)
	}
}

// While the identity of the monitors cannot be read (session locked, display mode changing), they must not be looked up
// by the old device name in the yield record. When the session is locked after renumbering by docking (the identity
// read before showed that the yielded one is now DISPLAY3), DISPLAY3 stays yielded, not the monitor that got the old
// number DISPLAY2.
func TestYieldUnreadIdentityKeepsLastResolved(t *testing.T) {
	pri := geom.Monitor{Device: "DISPLAY1", Primary: true, ID: `AUO0001\4&1&0&UID1`, TargetRead: true}
	a := geom.Monitor{Device: "DISPLAY2", ID: `AOC2702\5&1&0&UID2`, TargetRead: true}
	b := geom.Monitor{Device: "DISPLAY3", ID: `DEL4100\5&2&0&UID3`, TargetRead: true}
	_, open := ApplyYield(nil, nil, pri, true, false)
	yielded, open := ApplyYield(nil, open, a, true, true) // recorded as DISPLAY2@<A>
	a.Device, b.Device = "DISPLAY3", "DISPLAY2"           // renumbered by docking
	var memo YieldMemo
	if got, _ := memo.Effective([]geom.Monitor{pri, a, b}, yielded, open); fmt.Sprint(got) != "[DISPLAY3]" {
		t.Fatalf("identity read: %v, want [DISPLAY3]", got)
	}
	ua, ub := geom.Monitor{Device: a.Device}, geom.Monitor{Device: b.Device} // session locked: the identity cannot be read
	upri := geom.Monitor{Device: pri.Device, Primary: true}
	if got, explicit := memo.Effective([]geom.Monitor{upri, ua, ub}, yielded, open); fmt.Sprint(got, explicit) != "[DISPLAY3] [DISPLAY3]" {
		t.Errorf("yielded %v with an unread identity (explicit %v), want [DISPLAY3] as last resolved by identity", got, explicit)
	}
	// Identity read again: resolved from the records again (no longer yielded after a reclaim)
	yielded, _ = ApplyYield(yielded, open, a, true, false)
	if got, _ := memo.Effective([]geom.Monitor{pri, a, b}, yielded, open); len(got) != 0 {
		t.Errorf("after reclaim: %v", got)
	}
	if got, _ := memo.Effective([]geom.Monitor{upri, ua, ub}, yielded, open); len(got) != 0 {
		t.Errorf("unread identity after reclaim: %v, want still not yielded", got)
	}
	// A monitor whose identity was never read is not yielded
	var fresh YieldMemo
	if got := fresh.Devices([]geom.Monitor{{Device: "DISPLAY2"}}, []string{"DISPLAY2@x"}); len(got) != 0 {
		t.Errorf("identity never read: %v", got)
	}
}

// A reclaim with an unread identity must not delete the yield record of another monitor by device name.
func TestReclaimUnreadIdentityKeepsRecord(t *testing.T) {
	a := geom.Monitor{Device: "DISPLAY2", ID: `AOC2702\5&1&0&UID2`, TargetRead: true}
	yielded, _ := ApplyYield(nil, nil, a, true, true)
	unread := geom.Monitor{Device: "DISPLAY2"} // may already be another monitor
	if got, _ := ApplyYield(yielded, nil, unread, true, false); fmt.Sprint(got) != fmt.Sprint(yielded) {
		t.Errorf("reclaim with an unread identity deleted the record: %v → %v", yielded, got)
	}
}
