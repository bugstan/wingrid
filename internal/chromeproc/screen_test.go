package chromeproc

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/bugstan/wingrid/internal/geom"
)

// Monitors of the test machine (2026-10-02, in EnumDisplayMonitors order): primary DISPLAY5 2560×1440 at the origin; right DISPLAY1, the laptop
// panel, 2560×1600 (work area height 1552); left DISPLAY9, portrait 1440×2560 at (-1440,-402) (work area height 2512). All at 100%.
var localMons = []geom.Monitor{
	{Device: "DISPLAY5", Primary: true, Bounds: geom.Rect{W: 2560, H: 1440}, Work: geom.Rect{W: 2560, H: 1392}},
	{Device: "DISPLAY1", Bounds: geom.Rect{X: 2560, W: 2560, H: 1600}, Work: geom.Rect{X: 2560, W: 2560, H: 1552}},
	{Device: "DISPLAY9", Bounds: geom.Rect{X: -1440, Y: -402, W: 1440, H: 2560}, Work: geom.Rect{X: -1440, Y: -402, W: 1440, H: 2512}},
}

func bounds(mons []geom.Monitor) []geom.Rect {
	out := make([]geom.Rect, len(mons))
	for i, m := range mons {
		out[i] = m.Bounds
	}
	return out
}

func TestLayoutScreens(t *testing.T) {
	px := bounds(localMons)
	// Current behavior at a forced 1.5: sizes ÷ 2.25, offsets between screens ÷ 1.5 (offset 402 of the left screen → 268)
	want := []geom.Rect{{W: 1138, H: 640}, {X: 1138, W: 1138, H: 711}, {X: -640, Y: -268, W: 640, H: 1137}}
	// With sizes divided only once the layout is proportional to the physical one
	wantAlt := []geom.Rect{{W: 1707, H: 960}, {X: 1707, W: 1708, H: 1067}, {X: -960, Y: -268, W: 960, H: 1707}}
	for i, sc := range layoutScreens(px, 1.5, true) {
		if sc.dip != want[i] || sc.px != px[i] {
			t.Errorf("current %s: %v, want %v", localMons[i].Device, sc.dip, want[i])
		}
	}
	for i, sc := range layoutScreens(px, 1.5, false) {
		if sc.dip != wantAlt[i] {
			t.Errorf("divided once %s: %v, want %v", localMons[i].Device, sc.dip, wantAlt[i])
		}
	}
	if layoutScreens([]geom.Rect{{X: 10, W: 100, H: 100}}, 1.5, true) != nil || layoutScreens(nil, 1.5, true) != nil {
		t.Error("should return nil without a primary screen at (0,0)")
	}
	// The float arithmetic of offsets matches Chrome: -402 / 2560 × (2560 / 1.5) is exactly -268 and does not round to -269
	if got := scaleOffset(2560, 1.5, -402); got != -268 {
		t.Errorf("scaleOffset = %d", got)
	}
}

// Measured with Chrome 154 on 2026-10-02: command line DIPs → physical rectangle of the created window (GetWindowRect)
func TestWindowRectMeasured(t *testing.T) {
	cur := layoutScreens(bounds(localMons), 1.5, true)
	cases := []struct{ dip, px geom.Rect }{
		{geom.Rect{X: 1707, W: 427, H: 1035}, geom.Rect{X: 3414, W: 641, H: 1553}},                   // old algorithm, slot 1
		{geom.Rect{X: 2560, W: 427, H: 1035}, geom.Rect{X: 4693, W: 641, H: 1553}},                   // old algorithm, slot 3
		{geom.Rect{X: 2987, W: 427, H: 1035}, geom.Rect{X: 5334, W: 641, H: 1553}},                   // old algorithm, slot 4: entirely off screen
		{geom.Rect{X: -960, Y: -268, W: 480, H: 837}, geom.Rect{X: -1920, Y: -402, W: 720, H: 1256}}, // old algorithm, slot 5
		{geom.Rect{X: -480, Y: -268, W: 480, H: 837}, geom.Rect{X: -1200, Y: -402, W: 720, H: 1256}}, // old algorithm, slot 6
		{geom.Rect{X: 2418, W: 427, H: 1035}, geom.Rect{X: 4480, W: 641, H: 1553}},                   // converted by Chrome's origin: slot 4
		{geom.Rect{X: -640, Y: -268, W: 480, H: 837}, geom.Rect{X: -1440, Y: -402, W: 720, H: 1256}}, // slot 5
		{geom.Rect{X: -640, Y: 569, W: 480, H: 837}, geom.Rect{X: -1440, Y: 854, W: 720, H: 1256}},   // slot 7
	}
	for _, c := range cases {
		if got := windowRect(cur, c.dip, 1.5); got != c.px {
			t.Errorf("DIP %v → %v, measured %v", c.dip, got, c.px)
		}
	}
	// With the old algorithm the first frame of slot 4 intersected no monitor, so Explorer put the button on the taskbar of the primary monitor
	if o := ownerOf(bounds(localMons), windowRect(cur, geom.Rect{X: 2987, W: 427, H: 1035}, 1.5)); o != -1 {
		t.Errorf("old algorithm: slot 4 belongs to %d", o)
	}
	// Before the change to 4 columns the right monitor was at 150% with 3 slots (the rightmost at x=4266): the old algorithm moved the first frame to 5119, overlapping the right monitor by exactly 1 pixel, so the button still landed correctly
	if w := windowRect(cur, geom.Rect{X: 2844, W: 569, H: 1019}, 1.5); w.X != 5119 {
		t.Errorf("first frame of the rightmost of the 3 old slots %v", w)
	}
}

// The 12 slots computed for the test machine (right 1 to 4, left 5 to 8, primary 9 to 12, 4-pixel gaps): the DIP values and the position of the first
// frame (outer frame including the invisible border) under the current behavior. 4, 5, 9 and 10 are created exactly in place, 3, 7 and 11 are off
// by 1 pixel (DIP rounding), the others first appear elsewhere on the same monitor and are then moved into their slots. The first
// frame of slots on the primary monitor (used once it is opened with reclaim) does not reach into another monitor.
func TestToDIPLocalSlots(t *testing.T) {
	px := bounds(localMons)
	cur, alt := layoutScreens(px, 1.5, true), layoutScreens(px, 1.5, false)
	slots, _ := geom.ComputeSlots(localMons)
	cases := []struct {
		dip, first geom.Rect
		mon        int
	}{
		{geom.Rect{X: 1707, W: 425, H: 1035}, geom.Rect{X: 3414, W: 638, H: 1553}, 1},
		{geom.Rect{X: 1707, W: 425, H: 1035}, geom.Rect{X: 3414, W: 638, H: 1553}, 1},
		{geom.Rect{X: 1993, W: 425, H: 1035}, geom.Rect{X: 3843, W: 638, H: 1553}, 1},
		{geom.Rect{X: 2420, W: 425, H: 1035}, geom.Rect{X: 4483, W: 638, H: 1553}, 1},
		{geom.Rect{X: -640, Y: -268, W: 479, H: 836}, geom.Rect{X: -1440, Y: -402, W: 719, H: 1254}, 2},
		{geom.Rect{X: -479, Y: -268, W: 479, H: 836}, geom.Rect{X: -1199, Y: -402, W: 719, H: 1254}, 2},
		{geom.Rect{X: -640, Y: 571, W: 479, H: 836}, geom.Rect{X: -1440, Y: 857, W: 719, H: 1255}, 2},
		{geom.Rect{X: -479, Y: 571, W: 479, H: 836}, geom.Rect{X: -1199, Y: 857, W: 719, H: 1255}, 2},
		{geom.Rect{W: 425, H: 928}, geom.Rect{W: 638, H: 1392}, 0},
		{geom.Rect{X: 427, W: 425, H: 928}, geom.Rect{X: 641, W: 638, H: 1392}, 0},
		{geom.Rect{X: 855, W: 425, H: 928}, geom.Rect{X: 1283, W: 638, H: 1392}, 0},
		{geom.Rect{X: 914, W: 425, H: 928}, geom.Rect{X: 1371, W: 638, H: 1392}, 0}, // the right side of the primary monitor cannot be reached: first appears entirely on the primary monitor
	}
	if len(slots) != len(cases) {
		t.Fatalf("%d slots on the test machine: %v", len(slots), slots)
	}
	for i, c := range cases {
		sl := slots[i]
		d := ToDIP(sl.Rect, localMons, 1.5)
		if d != c.dip {
			t.Errorf("slot %d %v: DIP %v, want %v", sl.No, sl.Rect, d, c.dip)
		}
		if w := windowRect(cur, d, 1.5); w != c.first {
			t.Errorf("slot %d: first frame %v, want %v", sl.No, w, c.first)
		}
		// In both layouts the first frame lies entirely inside the target monitor (allowing 1 extra pixel of the invisible border on the right and bottom from rounding DIP × 1.5); slots not on the primary monitor do not touch it
		for name, ss := range map[string][]screen{"current": cur, "divided once": alt} {
			w, m := windowRect(ss, d, 1.5), px[c.mon]
			if o := ownerOf(px, w); o != c.mon || w.X < m.X || w.Y < m.Y || w.Right() > m.Right()+1 || w.Bottom() > m.Bottom()+1 {
				t.Errorf("slot %d (%s): first frame %v belongs to %d, not inside target monitor %v", sl.No, name, w, o, m)
			}
			for j := range px {
				// Slots on secondary monitors must not touch the primary one (index 0), and slots on the primary one must not touch the secondary ones
				forbidden := c.mon != 0 && j == 0 || c.mon == 0 && j != 0
				if forbidden && geom.Intersect(w, px[j]).Area() > 0 {
					t.Errorf("slot %d (%s): first frame %v touches monitor %d", sl.No, name, w, j)
				}
			}
		}
	}
}

// All slots computed for various arrangements: under the current behavior every first frame belongs to the monitor of its slot, and slots not on the
// primary monitor do not touch it (slots on the primary monitor are used once it is opened with reclaim and are there anyway). The same holds
// with "sizes divided once" for arrangements where both layouts can be satisfied. With vertically offset monitors, a second monitor in a
// chain and the like, the origins of the two layouts differ by more than the slot's margin inside the monitor, so only the current behavior counts.
func TestToDIPLayouts(t *testing.T) {
	mon := func(dev string, x, y, w, h int, primary bool) geom.Monitor {
		r := geom.Rect{X: x, Y: y, W: w, H: h}
		return geom.Monitor{Device: dev, Primary: primary, Bounds: r, Work: geom.Rect{X: x, Y: y, W: w, H: h - 48}}
	}
	layouts := []struct {
		name   string
		mons   []geom.Monitor
		bothOK bool
	}{
		{"test machine", localMons, true},
		{"one on each side (tops aligned)", []geom.Monitor{mon("L", -2560, 0, 2560, 1600, false), mon("P", 0, 0, 2560, 1440, true), mon("R", 2560, 0, 2560, 1600, false)}, true},
		{"one on each side (vertically offset)", []geom.Monitor{mon("L", -2560, -300, 2560, 1600, false), mon("P", 0, 0, 2560, 1440, true), mon("R", 2560, 100, 2560, 1600, false)}, false},
		{"on the left, bottoms aligned", []geom.Monitor{mon("P", 0, 0, 2560, 1600, true), mon("L", -1440, -960, 1440, 2560, false)}, true},
		{"two stacked on the right", []geom.Monitor{mon("P", 0, 0, 2560, 1440, true), mon("R1", 2560, -1600, 2560, 1600, false), mon("R2", 2560, 0, 2560, 1600, false)}, false},
		{"secondary above", []geom.Monitor{mon("P", 0, 0, 1920, 1080, true), mon("T", -320, -1440, 2560, 1440, false)}, false},
		{"secondary below", []geom.Monitor{mon("P", 0, 0, 2560, 1440, true), mon("B", 400, 1440, 2560, 1600, false)}, false},
		{"chain of two on the right", []geom.Monitor{mon("P", 0, 0, 1920, 1080, true), mon("R1", 1920, 0, 2560, 1440, false), mon("R2", 4480, 200, 1440, 2560, false)}, false},
		{"4K primary with one on each side", []geom.Monitor{mon("P", 0, 0, 3840, 2160, true), mon("L", -2560, 400, 2560, 1440, false), mon("R", 3840, -300, 2560, 1600, false)}, false},
	}
	for _, l := range layouts {
		px := bounds(l.mons)
		primary := -1
		for i, m := range l.mons {
			if m.Primary {
				primary = i
			}
		}
		cur, alt := layoutScreens(px, 1.5, true), layoutScreens(px, 1.5, false)
		slots, _ := geom.ComputeSlots(l.mons)
		if len(slots) == 0 {
			t.Errorf("%s: no slots", l.name)
		}
		allBoth := true
		for _, sl := range slots {
			d := ToDIP(sl.Rect, l.mons, 1.5)
			want := ownerOf(px, sl.Rect)
			fits := func(ss []screen) (geom.Rect, bool) {
				w := windowRect(ss, d, 1.5)
				return w, ownerOf(px, w) == want && (want == primary || geom.Intersect(w, px[primary]).Area() == 0)
			}
			if w, ok := fits(cur); !ok {
				t.Errorf("%s slot %d %v: DIP %v → first frame %v, not on target monitor %d or touching the primary one", l.name, sl.No, sl.Rect, d, w, want)
			}
			if _, ok := fits(alt); !ok {
				allBoth = false
				if l.bothOK {
					t.Errorf("%s slot %d %v (divided once): DIP %v is not on the target monitor or touches the primary one", l.name, sl.No, sl.Rect, d)
				}
			}
		}
		if !l.bothOK && allBoth {
			t.Logf("%s: both layouts are satisfied (bothOK could be true)", l.name)
		}
	}
}

func TestToDIPFallback(t *testing.T) {
	r := geom.Rect{X: -721, Y: 854, W: 721, H: 1257}
	// Without monitors or a primary monitor at (0,0): global coordinates ÷ scale, rounded (.5 away from 0)
	naive := geom.Rect{X: -481, Y: 569, W: 481, H: 838}
	if got := ToDIP(r, nil, 1.5); got != naive {
		t.Errorf("no monitors: %v", got)
	}
	odd := []geom.Monitor{{Device: "X", Primary: true, Bounds: geom.Rect{X: 5, W: 1920, H: 1080}}}
	if got := ToDIP(r, odd, 1.5); got != naive {
		t.Errorf("no primary monitor at the origin: %v", got)
	}
	// Development slots off screen: converted by the nearest monitor, the first frame is exactly at the slot and still outside all monitors
	px := bounds(localMons)
	cur := layoutScreens(px, 1.5, true)
	for _, slot := range []geom.Rect{{X: 10000, W: 640, H: 1552}, {X: -5000, Y: 3000, W: 720, H: 1256}, {X: 3000, Y: 5000, W: 640, H: 1552}} {
		d := ToDIP(slot, localMons, 1.5)
		w := windowRect(cur, d, 1.5)
		if ownerOf(px, w) != -1 || w.X != slot.X || w.Y != slot.Y {
			t.Errorf("off-screen slot %v: DIP %v → first frame %v", slot, d, w)
		}
	}
	// If width and height are not multiples of 1.5, the size is rounded; the first frame still stays within the right edge of the target monitor (allowing 1 pixel of the invisible border from rounding)
	d := ToDIP(geom.Rect{X: 4479, W: 641, H: 1551}, localMons, 1.5)
	if w := windowRect(cur, d, 1.5); d.W != 427 || d.H != 1034 || w.Right() > 5121 || ownerOf(px, w) != 1 {
		t.Errorf("rounding: DIP %v → first frame %v", d, w)
	}
}

// Two known examples: with sizes divided twice and offsets once, the joined DIP rectangles overlap and Chrome moves them apart with DeIntersectDisplays.
func TestLayoutScreensDeIntersect(t *testing.T) {
	cases := []struct {
		px, want []geom.Rect
	}{
		{ // the portrait screen below the primary one overlaps the 4K screen on the right (the offset 761 of the 4K screen exceeds the primary DIP height 640 and is clamped to 640): the portrait screen is closer to the origin and settles first, the 4K screen moves right by 272
			[]geom.Rect{{W: 2560, H: 1440}, {X: 1395, Y: 1440, W: 1080, H: 1920}, {X: 2560, Y: 1142, W: 3840, H: 2160}},
			[]geom.Rect{{W: 1138, H: 640}, {X: 930, Y: 640, W: 480, H: 853}, {X: 1410, Y: 640, W: 1706, H: 960}},
		},
	}
	for _, c := range cases {
		got := layoutScreens(c.px, 1.5, true)
		for i := range c.want {
			if got[i].dip != c.want[i] {
				t.Errorf("%v: screen %d is %v, want %v", c.px, i, got[i].dip, c.want[i])
			}
		}
	}
	px := []geom.Rect{{W: 1440, H: 2560}, {X: 1851, Y: -1435, W: 3840, H: 2160}, {X: -709, Y: -1600, W: 2560, H: 1600}, {X: 1488, Y: 725, W: 2560, H: 1440}}
	for _, double := range []bool{true, false} {
		ss := layoutScreens(px, 1.5, double)
		for i := range ss {
			for j := range i {
				if in := geom.Intersect(ss[i].dip, ss[j].dip); in.W > 0 && in.H > 0 {
					t.Errorf("double=%v: screens %d and %d still overlap %v %v", double, j, i, ss[j].dip, ss[i].dip)
				}
			}
		}
	}
}

// randomLayout generates a random valid arrangement (one that Windows display settings allow): the primary monitor at the origin, every other one sharing an edge of positive length with an existing one, no overlaps, in shuffled order.
func randomLayout(rng *rand.Rand) []geom.Monitor {
	sizes := [][2]int{{1920, 1080}, {2560, 1440}, {2560, 1600}, {3840, 2160}, {3440, 1440}, {1366, 768}, {2880, 1800},
		{1080, 1920}, {1440, 2560}, {1600, 2560}, {2160, 3840}, {1200, 1920}}
	pick := func() (int, int) { s := sizes[rng.IntN(len(sizes))]; return s[0], s[1] }
	w, h := pick()
	rs := []geom.Rect{{W: w, H: h}}
	n := 2 + rng.IntN(3)
	for tries := 0; len(rs) < n && tries < 200; tries++ {
		p := rs[rng.IntN(len(rs))]
		w, h := pick()
		var r geom.Rect
		switch rng.IntN(4) {
		case 0: // top
			r = geom.Rect{X: p.X - w + 1 + rng.IntN(p.W+w-1), Y: p.Y - h, W: w, H: h}
		case 1: // right
			r = geom.Rect{X: p.Right(), Y: p.Y - h + 1 + rng.IntN(p.H+h-1), W: w, H: h}
		case 2: // bottom
			r = geom.Rect{X: p.X - w + 1 + rng.IntN(p.W+w-1), Y: p.Bottom(), W: w, H: h}
		default: // left
			r = geom.Rect{X: p.X - w, Y: p.Y - h + 1 + rng.IntN(p.H+h-1), W: w, H: h}
		}
		ok := true
		for _, q := range rs {
			if in := geom.Intersect(q, r); in.W > 0 && in.H > 0 {
				ok = false
				break
			}
		}
		if ok {
			rs = append(rs, r)
		}
	}
	mons := make([]geom.Monitor, len(rs))
	for i, r := range rs {
		mons[i] = geom.Monitor{Device: fmt.Sprintf("D%d", i), Primary: i == 0, Bounds: r, Work: geom.Rect{X: r.X, Y: r.Y, W: r.W, H: r.H - 48}}
	}
	rng.Shuffle(len(mons), func(i, j int) { mons[i], mons[j] = mons[j], mons[i] })
	return mons
}

// Random valid arrangements with a fixed seed, plus two known examples: in Chrome's layout (with overlaps resolved) the DIP rectangles of the screens
// do not overlap, and the first frame of every slot belongs to the monitor of the slot and does not touch the primary one. Exception: for slots
// that touch the primary monitor and span the full width or height, when that is an exact multiple of 1.5, rounding DIP × 1.5 makes the outer
// frame 1 pixel larger (invisible border), which reaches one column or row into the primary monitor; these are only counted, not failed.
// The model without resolving overlaps had 164 first frames off the target monitor in this set.
func TestToDIPRandomLayouts(t *testing.T) {
	mon := func(x, y, w, h int, primary bool) geom.Monitor {
		r := geom.Rect{X: x, Y: y, W: w, H: h}
		return geom.Monitor{Primary: primary, Bounds: r, Work: geom.Rect{X: x, Y: y, W: w, H: h - 48}}
	}
	fixed := [][]geom.Monitor{
		{mon(0, 0, 2560, 1440, true), mon(1395, 1440, 1080, 1920, false), mon(2560, 1142, 3840, 2160, false)},
		{mon(0, 0, 1440, 2560, true), mon(1851, -1435, 3840, 2160, false), mon(-709, -1600, 2560, 1600, false), mon(1488, 725, 2560, 1440, false)},
	}
	rng := rand.New(rand.NewPCG(20261002, 1))
	layouts, slotsN, bad, strip := 20000, 0, 0, 0
	for k := range len(fixed) + layouts {
		mons := func() []geom.Monitor {
			if k < len(fixed) {
				return fixed[k]
			}
			return randomLayout(rng)
		}()
		px := bounds(mons)
		primary := -1
		for i, m := range mons {
			if m.Primary {
				primary = i
			}
		}
		cur := layoutScreens(px, 1.5, true)
		for i := range cur {
			for j := range i {
				if in := geom.Intersect(cur[i].dip, cur[j].dip); in.W > 0 && in.H > 0 {
					t.Fatalf("%v: DIP rectangles overlap %v %v", px, cur[j].dip, cur[i].dip)
				}
			}
		}
		slots, _ := geom.ComputeSlots(mons)
		for _, sl := range slots {
			slotsN++
			d := ToDIP(sl.Rect, mons, 1.5)
			w := windowRect(cur, d, 1.5)
			target := ownerOf(px, sl.Rect)
			in := geom.Intersect(w, px[primary])
			if target == primary { // slots on the primary monitor (used once it is opened with reclaim) are there anyway: the first frame must belong to it and not reach into another one
				in = geom.Rect{}
				for i := range px {
					if o := geom.Intersect(w, px[i]); i != primary && o.Area() > in.Area() {
						in = o
					}
				}
			}
			if in.Area() > 0 && (in.W == 1 || in.H == 1) {
				strip++
			}
			if ownerOf(px, w) != target || in.W > 1 && in.H > 1 {
				bad++
				if bad <= 10 {
					t.Errorf("%v slot %v: DIP %v → first frame %v, not on the target monitor or touching the primary one", px, sl.Rect, d, w)
				}
			}
		}
	}
	t.Logf("%d arrangements, %d slots: %d first frames off the target monitor or touching the primary one (for slots on the primary one: touching another), %d outer frames reaching 1 pixel into an adjacent monitor", len(fixed)+layouts, slotsN, bad, strip)
	if bad > 0 {
		t.Errorf("%d first frames off the target monitor or touching the primary one", bad)
	}
}
