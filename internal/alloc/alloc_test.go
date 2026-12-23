package alloc

import (
	"strings"
	"testing"

	"github.com/bugstan/wingrid/internal/geom"
)

// Layout of the test machine: primary monitor DISPLAY5 (120 Hz, yielded by default, 4 slots), right monitor DISPLAY1, a
// laptop with 3 slots (60 Hz), left monitor DISPLAY9 on DisplayLink with 4 slots (120 Hz).
func machine(rightHz float64) []Monitor {
	return []Monitor{
		{Monitor: geom.Monitor{Device: "DISPLAY5", Primary: true, Bounds: geom.Rect{W: 2560, H: 1440}, Scale: 1, RefreshHz: 120, Adapter: "NVIDIA", Output: "hdmi", Position: "Center", Vendor: "AOC", Name: "M27Q100"}, Yielded: true, AllSlots: 4},
		{Monitor: geom.Monitor{Device: "DISPLAY1", Bounds: geom.Rect{X: 2560, W: 2560, H: 1600}, Scale: 1.5, RefreshHz: rightHz, Adapter: "Intel(R) Graphics", Output: "internal", Position: "Right", Vendor: "AUO", Builtin: true}, Slots: 3, AllSlots: 3},
		{Monitor: geom.Monitor{Device: "DISPLAY9", Bounds: geom.Rect{X: -1440, W: 1440, H: 2560}, Scale: 1, RefreshHz: 120, Adapter: "DisplayLink USB Device", Output: "displayport", Position: "Left"}, Slots: 4, AllSlots: 4},
	}
}

func slots(nos ...int) []geom.Slot {
	var out []geom.Slot
	for _, n := range nos {
		d := "DISPLAY1"
		if n >= 4 {
			d = "DISPLAY9"
		}
		out = append(out, geom.Slot{No: n, Device: d})
	}
	return out
}

func nos(ss []geom.Slot) []int {
	var out []int
	for _, s := range ss {
		out = append(out, s.No)
	}
	return out
}

func eq(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestCheck(t *testing.T) {
	m := machine(60)
	if msg := Check(Need{N: 2, MinHz: 120}, m, 7); msg != "" {
		t.Fatalf("the left monitor with 120 Hz and 4 slots should satisfy two on the same monitor: %s", msg)
	}
	if msg := Check(Need{N: 1}, m, 7); msg != "" {
		t.Fatal(msg)
	}
	// With the left monitor yielded only the right one with 60 Hz is left: the error must give the state of each monitor and the next steps
	m[2].Yielded, m[2].Slots = true, 0
	msg := Check(Need{N: 2, MinHz: 120}, m, 7)
	for _, want := range []string{"no connected monitor can satisfy the request", "2 instances on the same monitor", "≥120 Hz", "Right · AUO (built-in, DISPLAY1): 2560×1600, scale 150%, 60 Hz, Intel(R) Graphics, internal, 3 slots",
		"Left (DISPLAY9)", "yielded (4 slots)", "raise the refresh rate of Right (DISPLAY1) to 120 Hz or higher", "reclaim the yielded monitor Left (DISPLAY9) (wingrid reclaim -monitor DISPLAY9",
		"Center · AOC M27Q100 (primary, DISPLAY5): 2560×1440, scale 100%, 120 Hz, NVIDIA, hdmi, primary monitor not open (4 slots)", "open the primary monitor (Center, DISPLAY5): wingrid reclaim -monitor primary"} {
		if !strings.Contains(msg, want) {
			t.Errorf("%q missing from the error: %s", want, msg)
		}
	}
	// Without a refresh rate requirement 60 Hz is fine too
	if msg := Check(Need{N: 2}, m, 7); msg != "" {
		t.Fatal(msg)
	}
	// A group larger than the slots of one monitor
	msg = Check(Need{N: 5}, machine(60), 7)
	if !strings.Contains(msg, "no single monitor has more than 4 slots") {
		t.Fatalf("should mention the slot limit of a single monitor: %s", msg)
	}
	if msg := Check(Need{N: 8}, machine(60), 7); !strings.Contains(msg, "port pool limit") {
		t.Fatal(msg)
	}
	// An unknown refresh rate (0) does not satisfy a request with a requirement
	m = machine(0)
	m[2].RefreshHz = 0
	if msg := Check(Need{N: 1, MinHz: 120}, m, 7); msg == "" || !strings.Contains(msg, "refresh rate unknown") {
		t.Fatalf("an unknown refresh rate should not satisfy the request: %q", msg)
	}
	// With a known maximum refresh rate: suggest raising it where possible, otherwise state the limit
	m = machine(60)
	m[1].MaxRefreshHz, m[2].MaxRefreshHz = 240, 120
	msg = Check(Need{N: 1, MinHz: 200}, m, 7)
	if !strings.Contains(msg, "raise the refresh rate of Right (DISPLAY1) to 200 Hz") || !strings.Contains(msg, "Left (DISPLAY9) supports at most 120 Hz at its current resolution") || !strings.Contains(msg, "60 Hz (max 240 Hz)") {
		t.Fatalf("%s", msg)
	}
	// The primary monitor with 120 Hz is not enough for 200 Hz: suggest neither opening it nor raising its refresh rate
	if strings.Contains(msg, "DISPLAY5") && (strings.Contains(msg, "open the primary monitor") || strings.Contains(msg, "raise the refresh rate of Center")) {
		t.Fatalf("a primary monitor that cannot meet the requirement should not be suggested: %s", msg)
	}
	// The current refresh rate of the primary monitor is too low but its maximum is enough: suggest opening it and
	// raising the rate (the only way that works)
	m = machine(60)
	m[0].RefreshHz, m[0].MaxRefreshHz = 60, 144
	m[1].MaxRefreshHz, m[2].RefreshHz, m[2].MaxRefreshHz = 60, 60, 60
	msg = Check(Need{N: 2, MinHz: 120}, m, 7)
	if !strings.Contains(msg, "open the primary monitor (Center, DISPLAY5) and raise its refresh rate to 120 Hz or higher") || !strings.Contains(msg, "reclaim -monitor primary") {
		t.Fatalf("should suggest opening the primary monitor and raising its refresh rate: %s", msg)
	}
	// The maximum of the primary monitor is not enough either: no suggestion
	m[0].MaxRefreshHz = 100
	if msg = Check(Need{N: 2, MinHz: 120}, m, 7); strings.Contains(msg, "open the primary monitor") {
		t.Fatalf("opening a primary monitor that cannot reach the requirement should not be suggested: %s", msg)
	}
	// The suggestion to open the primary monitor comes after the other next steps
	m = machine(60)
	m[2].Yielded, m[2].Slots = true, 0
	msg = Check(Need{N: 2, MinHz: 120}, m, 7)
	if i, j := strings.Index(msg, "reclaim the yielded"), strings.Index(msg, "open the primary monitor"); i < 0 || j < i {
		t.Fatalf("opening the primary monitor should come last: %s", msg)
	}
	// Fractional NTSC rates count within the tolerance
	m = machine(119.88)
	m[2].RefreshHz = 59.94
	if msg := Check(Need{N: 3, MinHz: 120}, m, 7); msg != "" {
		t.Fatalf("119.88 Hz should count as 120: %s", msg)
	}
}

func TestScheduleGroupSameMonitor(t *testing.T) {
	m := machine(60)
	// Slots 2 and 3 on the right and 5 and 7 on the left are free: two on the same monitor with ≥120 Hz fit only on the left
	p := Schedule([]Req{{ID: 1, Need: Need{N: 2, MinHz: 120}, Ready: true}}, slots(2, 3, 5, 7), m, 7)
	if !eq(nos(p.Grants[1]), []int{5, 7}) {
		t.Fatalf("should get 5 and 7 on the left: %v", p)
	}
	// Without a refresh rate requirement the first monitor with enough slots, in the order of the free slots
	p = Schedule([]Req{{ID: 1, Need: Need{N: 2}, Ready: true}}, slots(2, 3, 5, 7), m, 7)
	if !eq(nos(p.Grants[1]), []int{2, 3}) {
		t.Fatalf("should get 2 and 3 on the right: %v", p)
	}
	// Only 1 free slot on each monitor: two on the same monitor wait and are not split
	p = Schedule([]Req{{ID: 1, Need: Need{N: 2}, Ready: true}}, slots(3, 6), m, 7)
	if len(p.Grants) != 0 || p.Waiting[1] == "" {
		t.Fatalf("must not be split over monitors: %v", p)
	}
	// An ordinary single request takes any free slot
	p = Schedule([]Req{{ID: 1, Need: Need{N: 1}, Ready: true}}, slots(6), m, 7)
	if !eq(nos(p.Grants[1]), []int{6}) {
		t.Fatal(p)
	}
	// A single request with a refresh rate requirement skips the 60 Hz monitor
	p = Schedule([]Req{{ID: 1, Need: Need{N: 1, MinHz: 120}, Ready: true}}, slots(1, 2, 6), m, 7)
	if !eq(nos(p.Grants[1]), []int{6}) {
		t.Fatal(p)
	}
}

func TestScheduleFIFOAndNoStarvation(t *testing.T) {
	m := machine(60)
	// At the head are two on the same monitor with ≥120 Hz, but only slot 6 is free on the left; the ordinary requests
	// behind cannot take slot 6, only the free slot 2 on the right.
	q := []Req{{ID: 1, Need: Need{N: 2, MinHz: 120}, Ready: true}, {ID: 2, Need: Need{N: 1}, Ready: true}, {ID: 3, Need: Need{N: 1}, Ready: true}}
	p := Schedule(q, slots(2, 6), m, 7)
	if len(p.Grants[1]) != 0 || !strings.Contains(p.Waiting[1], "DISPLAY9") {
		t.Fatalf("the group should wait for DISPLAY9: %v", p)
	}
	if !eq(nos(p.Grants[2]), []int{2}) {
		t.Fatalf("the ordinary request should use slot 2 on the right meanwhile: %v", p)
	}
	if len(p.Grants[3]) != 0 {
		t.Fatalf("slot 6 is reserved for the group, so the third request should wait: %v", p)
	}
	// In the next round slot 4 on the left is free too: the group gets 4 and 6 first
	p = Schedule([]Req{q[0], q[2]}, slots(4, 6), m, 7)
	if !eq(nos(p.Grants[1]), []int{4, 6}) || len(p.Grants[3]) != 0 {
		t.Fatalf("the group should get 4 and 6 first: %v", p)
	}
	// A single request ahead of the group is still allocated first
	p = Schedule([]Req{{ID: 5, Need: Need{N: 1}, Ready: true}, {ID: 6, Need: Need{N: 2, MinHz: 120}, Ready: true}}, slots(4, 6, 7), m, 7)
	if !eq(nos(p.Grants[5]), []int{4}) || !eq(nos(p.Grants[6]), []int{6, 7}) {
		t.Fatalf("FIFO: %v", p)
	}
	// Group members still missing: the place is kept but nothing is reserved, and later requests are allocated as usual
	p = Schedule([]Req{{ID: 7, Need: Need{N: 2, MinHz: 120}}, {ID: 8, Need: Need{N: 1}, Ready: true}}, slots(6), m, 7)
	if !eq(nos(p.Grants[8]), []int{6}) || p.Waiting[7] == "" {
		t.Fatalf("an incomplete group should reserve nothing: %v", p)
	}
	// Not enough ports: the group reserves the remaining ports and later single requests cannot overtake it
	p = Schedule([]Req{{ID: 9, Need: Need{N: 2}, Ready: true}, {ID: 10, Need: Need{N: 1}, Ready: true}}, slots(1, 2, 3), m, 1)
	if len(p.Grants) != 0 || !strings.Contains(p.Waiting[9], "not enough ports") {
		t.Fatalf("port reservation: %v", p)
	}
}

func TestMonitorsOf(t *testing.T) {
	mons := []geom.Monitor{{Device: "DISPLAY9"}, {Device: "DISPLAY1"}, {Device: "DISPLAY5", Primary: true}}
	all := slots(1, 2, 3, 4, 5, 6, 7)
	usable := slots(1, 2, 3)
	out := MonitorsOf(mons, all, usable, []string{"DISPLAY9"})
	if out[0].Device != "DISPLAY1" || out[0].Slots != 3 || out[2].Device != "DISPLAY9" || out[2].Slots != 0 || out[2].AllSlots != 4 || !out[2].Yielded {
		t.Fatalf("%+v", out)
	}
}

// The target must have at least N slots in total; a request without a target reserves no ports; fixed slots on the
// primary monitor (development instance) are usable; an integer rate of 119 Hz counts as 120.
func TestScheduleTargetNeedsEnoughSlots(t *testing.T) {
	m := machine(120)
	m[1].Slots = 1 // only 1 usable slot left on the right (too few in total for two)
	// Slot 1 on the right is free and the left is full: a group of two on the same monitor must not reserve slot 1 for
	// itself; the single request behind it uses slot 1 as usual
	p := Schedule([]Req{{ID: 1, Need: Need{N: 2}, Ready: true}, {ID: 2, Need: Need{N: 1}, Ready: true}}, slots(1), m, 7)
	if !eq(nos(p.Grants[2]), []int{1}) {
		t.Fatalf("a monitor with too few slots in total should not be reserved as the target: %v", p)
	}
	// Without a target (no free slot on a monitor with a sufficient refresh rate) no port is reserved: the ordinary
	// request behind it gets the only port
	p = Schedule([]Req{{ID: 3, Need: Need{N: 1, MinHz: 200}, Ready: true}, {ID: 4, Need: Need{N: 1}, Ready: true}}, slots(5), machine(60), 1)
	if !eq(nos(p.Grants[4]), []int{5}) {
		t.Fatalf("without a target no port should be held: %v", p)
	}
}

func TestCheckFixedSlotsOnPrimaryAndIntegerHz(t *testing.T) {
	m := []Monitor{{Monitor: geom.Monitor{Device: "DISPLAY5", Primary: true, RefreshHz: 120}, Slots: 2, AllSlots: 2}}
	if msg := Check(Need{N: 2, MinHz: 120}, m, 7); msg != "" {
		t.Fatalf("fixed slots on the primary monitor should be usable: %s", msg)
	}
	if !geom.MeetsHz(119, 120) || !geom.MeetsHz(59, 60) || geom.MeetsHz(118.9, 120) {
		t.Fatal("tolerance for integer fallback refresh rates")
	}
}

// Against starvation only as many ports are reserved as free slots: the slots still missing on the target become free
// only when instances there exit, which also frees their ports, so there is no need to hold ports early. Otherwise a
// later single request would be blocked needlessly although another monitor has a free slot and there are enough ports.
func TestScheduleReservesPortsPerReservedSlot(t *testing.T) {
	m := machine(60)
	// At the head two on the same monitor with ≥120 Hz, only slot 6 free on the left, 2 free ports: the group reserves
	// slot 6 and 1 port, and the single request behind it uses slot 2 on the right with the other port
	p := Schedule([]Req{{ID: 1, Need: Need{N: 2, MinHz: 120}, Ready: true}, {ID: 2, Need: Need{N: 1}, Ready: true}}, slots(2, 6), m, 2)
	if len(p.Grants[1]) != 0 || !eq(nos(p.Grants[2]), []int{2}) {
		t.Fatalf("the single request should use slot 2 on the right: %v", p)
	}
	// With only 1 port left it stays with slot 6 reserved for the group, and the single request still waits
	p = Schedule([]Req{{ID: 1, Need: Need{N: 2, MinHz: 120}, Ready: true}, {ID: 2, Need: Need{N: 1}, Ready: true}}, slots(2, 6), m, 1)
	if len(p.Grants) != 0 {
		t.Fatalf("the only port should be kept for the group: %v", p)
	}
}
