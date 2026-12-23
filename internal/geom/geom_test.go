package geom

import (
	"reflect"
	"strings"
	"testing"
)

// Layout of the test machine (physical pixels): primary DISPLAY5 2560×1440; right DISPLAY1 150% 2560×1600 (work area height 1528); left
// portrait DISPLAY9 100% 1440×2560. (Since 2026-10-02 the right one has been at 100% with a 2560×1552 work area and the same number of slots, see
// TestComputeSlotsLaptop100.)
func machine() []Monitor {
	return []Monitor{
		{Device: "DISPLAY5", Primary: true, Bounds: Rect{0, 0, 2560, 1440}, Work: Rect{0, 0, 2560, 1392}, Scale: 1},
		{Device: "DISPLAY9", Bounds: Rect{-1440, -402, 1440, 2560}, Work: Rect{-1440, -402, 1440, 2512}, Scale: 1},
		{Device: "DISPLAY1", Bounds: Rect{2560, 0, 2560, 1600}, Work: Rect{2560, 0, 2560, 1528}, Scale: 1.5},
	}
}

func TestComputeSlotsMachine(t *testing.T) {
	slots, notes := ComputeSlots(machine())
	want := []struct {
		dev string
		r   Rect
	}{
		// 4-pixel gaps between slots, none along the edges of the work area; the rest stays in the slots: right monitor (2560-3×4)/4 = 637
		{"DISPLAY1", Rect{2560, 0, 637, 1528}},
		{"DISPLAY1", Rect{3201, 0, 637, 1528}},
		{"DISPLAY1", Rect{3842, 0, 637, 1528}},
		{"DISPLAY1", Rect{4483, 0, 637, 1528}},
		// Left monitor 2×2: (1440-4)/2 = 718, (2512-4)/2 = 1254
		{"DISPLAY9", Rect{-1440, -402, 718, 1254}}, // top left
		{"DISPLAY9", Rect{-718, -402, 718, 1254}},  // top right
		{"DISPLAY9", Rect{-1440, 856, 718, 1254}},  // bottom left
		{"DISPLAY9", Rect{-718, 856, 718, 1254}},   // bottom right
		// The primary monitor is numbered last (yielded by default, filtered by the yield state; divided by the same rules once opened)
		{"DISPLAY5", Rect{0, 0, 637, 1392}},
		{"DISPLAY5", Rect{641, 0, 637, 1392}},
		{"DISPLAY5", Rect{1282, 0, 637, 1392}},
		{"DISPLAY5", Rect{1923, 0, 637, 1392}},
	}
	if len(slots) != len(want) {
		t.Fatalf("%d slots, want %d: %+v", len(slots), len(want), slots)
	}
	for i, w := range want {
		s := slots[i]
		if s.No != i+1 || s.Device != w.dev || s.Rect != w.r {
			t.Errorf("slot %d = %+v, want %s %+v", i+1, s, w.dev, w.r)
		}
	}
	// Logical sizes always use DeviceScale: right slots 424×1018, left slots (monitor at 100%) 478×836; the viewport of both fits 400×800
	if s := slots[0]; s.Logical != (Size{424, 1018}) || s.Viewport.W < ViewportW || s.Viewport.H < ViewportH {
		t.Errorf("wrong logical size or viewport of a right slot: %+v", s)
	}
	if s := slots[4]; s.Logical != (Size{478, 836}) || s.Viewport != (Size{474, 804}) {
		t.Errorf("wrong logical size or viewport of a left slot: %+v", s)
	}
	if len(notes) != 0 {
		t.Errorf("unexpected notes: %v", notes)
	}
}

// Confirmed by eye on 2026-10-02: a laptop panel at 100% (work area 2560×1552) has 4 slots of 637×1552 with a 420×1002 CSS viewport; the left monitor 2×2 slots of 718×1254 with a 474×804 CSS viewport.
func TestComputeSlotsLaptop100(t *testing.T) {
	mons := machine()
	mons[2].Scale, mons[2].Work = 1, Rect{2560, 0, 2560, 1552}
	slots, _ := ComputeSlots(mons)
	n := map[string]int{}
	for _, s := range slots {
		n[s.Device]++
	}
	if n["DISPLAY1"] != 4 || n["DISPLAY9"] != 4 || slots[0].Rect != (Rect{2560, 0, 637, 1552}) || slots[4].Rect != (Rect{-1440, -402, 718, 1254}) {
		t.Fatalf("want 4 slots on the right monitor and 2×2 on the left: %v %+v", n, slots)
	}
	if v := slots[0].Viewport; v != (Size{420, 1002}) {
		t.Errorf("viewport of a right slot %+v, want 420×1002", v)
	}
	if v := slots[7].Viewport; v != (Size{474, 804}) {
		t.Errorf("viewport of a left slot %+v, want 474×804", v)
	}
	// Measured earlier without gaps: 720×1256 → 475×805
	if v := ViewportOf(720, 1256); v != (Size{475, 805}) {
		t.Errorf("viewport of 720×1256 is %+v, want 475×805", v)
	}
}

func TestBestGrid(t *testing.T) {
	cases := []struct{ w, h, cols, rows, gap int }{
		{2560, 1552, 4, 1, SlotGap}, {1440, 2512, 2, 2, SlotGap}, {606, 2000, 0, 0, 0}, {607, 1248, 1, 1, SlotGap}, {607, 1247, 0, 0, 0},
		// Without gaps 2 slots of 608 fit, with gaps 606 does not → no gaps, still 2 slots (the number of slots comes first)
		{1216, 2500, 2, 2, 0}, {1213, 2500, 1, 2, SlotGap}, {1218, 2500, 2, 2, SlotGap},
	}
	for _, c := range cases {
		if cols, rows, gap := bestGrid(c.w, c.h); cols != c.cols || rows != c.rows || gap != c.gap {
			t.Errorf("%d×%d: want %d×%d gap %d, got %d×%d gap %d", c.w, c.h, c.cols, c.rows, c.gap, cols, rows, gap)
		}
	}
}

func TestComputeSlotsCellsCoverWorkArea(t *testing.T) {
	mons := machine()
	slots, _ := ComputeSlots(mons)
	work := map[string]Rect{}
	for _, m := range mons {
		work[m.Device] = m.Work
	}
	byDev := map[string][]Slot{}
	for _, s := range slots {
		byDev[s.Device] = append(byDev[s.Device], s)
		if Intersect(s.Rect, work[s.Device]) != s.Rect {
			t.Errorf("slot %d exceeds the work area: %+v", s.No, s.Rect)
		}
		for _, o := range slots {
			if o.No != s.No && Intersect(o.Rect, s.Rect).Area() != 0 {
				t.Errorf("slots %d and %d overlap", s.No, o.No)
			}
		}
	}
	// On every monitor the slots reach all four edges, with exactly 4 pixels between adjacent ones
	for dev, ss := range byDev {
		w := work[dev]
		xs, ys := map[int]int{}, map[int]int{}
		for _, s := range ss {
			xs[s.Rect.X] = s.Rect.Right()
			ys[s.Rect.Y] = s.Rect.Bottom()
		}
		for _, edges := range []struct {
			m        map[int]int
			lo, hi   int
			dir, ref string
		}{{xs, w.X, w.Right(), "horizontal", dev}, {ys, w.Y, w.Bottom(), "vertical", dev}} {
			at := edges.lo
			for range edges.m {
				end, ok := edges.m[at]
				if !ok {
					t.Fatalf("%s %s: no slot at %d, or the gap is not %d: %v", edges.ref, edges.dir, at, SlotGap, edges.m)
				}
				if end == edges.hi {
					at = end
					break
				}
				at = end + SlotGap
			}
			if at != edges.hi {
				t.Errorf("%s %s: does not reach %d: %v", edges.ref, edges.dir, edges.hi, edges.m)
			}
		}
	}
}

// A monitor that would fit fewer slots with gaps gets none (the number of slots comes first); the others keep their gaps.
func TestComputeSlotsGapFallback(t *testing.T) {
	mons := []Monitor{
		{Device: "N", Bounds: Rect{0, 0, 1216, 2500}, Work: Rect{0, 0, 1216, 2500}, Scale: 1},
		{Device: "G", Bounds: Rect{1216, 0, 2560, 1552}, Work: Rect{1216, 0, 2560, 1552}, Scale: 1},
	}
	slots, notes := ComputeSlots(mons)
	var n, g []Rect
	for _, s := range slots {
		if s.Device == "N" {
			n = append(n, s.Rect)
		} else {
			g = append(g, s.Rect)
		}
	}
	if len(n) != 4 || n[0] != (Rect{0, 0, 608, 1250}) || n[1] != (Rect{608, 0, 608, 1250}) || n[2] != (Rect{0, 1250, 608, 1250}) {
		t.Errorf("monitor N should be 2×2 without gaps: %+v", n)
	}
	if len(g) != 4 || g[1].X != g[0].Right()+SlotGap {
		t.Errorf("monitor G should keep its gaps: %+v", g)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "N") || !strings.Contains(notes[0], "no gaps") {
		t.Errorf("the notes should say that monitor N has no gaps: %v", notes)
	}
}

func TestComputeSlotsFallback(t *testing.T) {
	// At DeviceScale 1.5 a slot needs at least 607×1248 physical pixels (400×800 CSS viewport + title bar and frame of the app window), whatever the monitor scale.
	// 1920×1200 landscape (any scale): a height of 1200 does not fit → no slots
	for _, sc := range []float64{1, 1.25, 1.5} {
		slots, notes := ComputeSlots([]Monitor{{Device: "A", Bounds: Rect{0, 0, 1920, 1200}, Work: Rect{0, 0, 1920, 1200}, Scale: sc}})
		if len(slots) != 0 || len(notes) != 1 || !strings.Contains(notes[0], "no slots") {
			t.Errorf("scale %v: 1920×1200 should have no slots: %+v %v", sc, slots, notes)
		}
	}
	// 2560×1600 landscape: 4 columns of 637 fit, 5 do not → 4; 1600×1440 landscape: 3 columns of 533 do not fit, 2 of 798 do → 2
	if slots, _ := ComputeSlots([]Monitor{{Device: "B", Bounds: Rect{0, 0, 2560, 1600}, Work: Rect{0, 0, 2560, 1600}, Scale: 1}}); len(slots) != 4 {
		t.Errorf("2560×1600 should have 4 columns: %+v", slots)
	}
	slots, notes := ComputeSlots([]Monitor{{Device: "C", Bounds: Rect{0, 0, 1600, 1440}, Work: Rect{0, 0, 1600, 1440}, Scale: 1.25}})
	if len(slots) != 2 || slots[0].Rect != (Rect{0, 0, 798, 1440}) || slots[1].Rect != (Rect{802, 0, 798, 1440}) || len(notes) != 0 {
		t.Errorf("1600×1440 should have 2 columns: %+v %v", slots, notes)
	}
	// Columns and rows are both tried: 3840×2560 landscape fits 6 columns and 2 rows → 12 slots, divided evenly with gaps
	slots, _ = ComputeSlots([]Monitor{{Device: "F", Bounds: Rect{0, 0, 3840, 2560}, Work: Rect{0, 0, 3840, 2560}, Scale: 1.5}})
	if len(slots) != 12 || slots[0].Rect != (Rect{0, 0, 636, 1278}) || slots[6].Rect != (Rect{0, 1282, 636, 1278}) {
		t.Errorf("3840×2560 should be 6×2: %d %+v", len(slots), slots)
	}
	// Portrait 1440×2560 (any scale): 2×2
	for _, sc := range []float64{1, 1.5} {
		if slots, _ := ComputeSlots([]Monitor{{Device: "D", Bounds: Rect{0, 0, 1440, 2560}, Work: Rect{0, 0, 1440, 2560}, Scale: sc}}); len(slots) != 4 {
			t.Errorf("scale %v: portrait 1440×2560 should be 2×2: %+v", sc, slots)
		}
	}
	// Portrait 1080×1920: 2×2 fails (width 540), 1×2 fails (height 960), 2×1 fails (width 540) → 1×1
	slots, notes = ComputeSlots([]Monitor{{Device: "E", Bounds: Rect{0, 0, 1080, 1920}, Work: Rect{0, 0, 1080, 1920}, Scale: 1}})
	if len(slots) != 1 || slots[0].Rect != (Rect{0, 0, 1080, 1920}) || len(notes) != 0 {
		t.Errorf("portrait 1080×1920 should be one slot covering the monitor: %+v %v", slots, notes)
	}
}

func TestComputeSlotsOrderMultipleMonitors(t *testing.T) {
	mons := []Monitor{
		{Device: "P2", Bounds: Rect{-1440, 0, 1440, 2560}, Work: Rect{-1440, 0, 1440, 2560}, Scale: 1},
		{Device: "L2", Bounds: Rect{5120, 0, 2560, 1600}, Work: Rect{5120, 0, 2560, 1600}, Scale: 1.5},
		{Device: "P1", Bounds: Rect{-2880, 0, 1440, 2560}, Work: Rect{-2880, 0, 1440, 2560}, Scale: 1},
		{Device: "M", Primary: true, Bounds: Rect{0, 0, 2560, 1440}, Work: Rect{0, 0, 2560, 1440}, Scale: 1},
		{Device: "L1", Bounds: Rect{2560, 0, 2560, 1600}, Work: Rect{2560, 0, 2560, 1600}, Scale: 1},
	}
	slots, _ := ComputeSlots(mons)
	var got []string
	for _, s := range slots {
		got = append(got, s.Device)
	}
	want := []string{"L1", "L1", "L1", "L1", "L2", "L2", "L2", "L2", "P1", "P1", "P1", "P1", "P2", "P2", "P2", "P2", "M", "M", "M", "M"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("numbering order %v, want %v", got, want)
	}
	for i, s := range slots {
		if s.No != i+1 {
			t.Errorf("numbers are not consecutive: %+v", s)
		}
	}
	// Within a portrait monitor: top left, top right, bottom left, bottom right
	p1 := slots[8:12]
	if !(p1[0].Rect.X < p1[1].Rect.X && p1[0].Rect.Y == p1[1].Rect.Y && p1[2].Rect.Y > p1[0].Rect.Y && p1[2].Rect.X == p1[0].Rect.X && p1[3].Rect.X == p1[1].Rect.X) {
		t.Errorf("wrong slot order on the portrait monitor: %+v", p1)
	}
}

func TestOccupancy(t *testing.T) {
	slot := Rect{0, 0, 1000, 1000}
	cases := []struct {
		name string
		win  Rect
		want bool
	}{
		{"covers it completely", Rect{-10, -10, 2000, 2000}, true},
		{"exactly 10% does not count", Rect{900, 0, 100, 1000}, false},
		{"more than 10%", Rect{899, 0, 200, 1000}, true},
		{"a few pixels at the edge", Rect{995, 0, 800, 1000}, false},
		{"no intersection", Rect{1000, 0, 500, 500}, false},
		{"a corner moved in", Rect{600, 600, 800, 800}, true},
	}
	for _, c := range cases {
		if got := Occupies(c.win, slot); got != c.want {
			t.Errorf("%s: occupied = %v, want %v (ratio %.3f)", c.name, got, c.want, OverlapRatio(c.win, slot))
		}
	}
}

func TestFreeAndCurrentSlot(t *testing.T) {
	slots, _ := ComputeSlots(machine())
	slots = slots[:8] // the slots 9 to 12 of the primary monitor are yielded by default; only the others matter here
	wins := []Rect{
		{2569, 0, 626, 1520},        // Chrome in slot 1 (visible frame slightly smaller than the slot)
		{-1440, -402, 1440, 2512},   // a maximized user window on the left portrait monitor, covering 5 to 8
		{3200 + 500, 100, 300, 300}, // a small window across slots 2 and 3, covering only about 5% of each
	}
	var got []int
	for _, s := range FreeSlots(slots, wins) {
		got = append(got, s.No)
	}
	if !reflect.DeepEqual(got, []int{2, 3, 4}) {
		t.Errorf("free slots %v, want [2 3 4]", got)
	}
	if n := CurrentSlot(wins[0], slots); n != 1 {
		t.Errorf("current slot %d, want 1", n)
	}
	if n := CurrentSlot(Rect{0, 0, 100, 100}, slots); n != 0 {
		t.Errorf("a window on the primary monitor should not be in any slot: %d", n)
	}
	// After moving from slot 2 to slot 3: 2 is free, 3 is occupied
	moved := []Rect{wins[0], wins[1], slots[2].Rect}
	got = nil
	for _, s := range FreeSlots(slots, moved) {
		got = append(got, s.No)
	}
	if !reflect.DeepEqual(got, []int{2, 4}) {
		t.Errorf("free slots after the move %v, want [2 4]", got)
	}
}
