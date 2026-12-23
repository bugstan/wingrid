package winmgr

import (
	"testing"

	"github.com/bugstan/wingrid/internal/geom"
)

// Layout of the test machine (physical pixels): portrait left monitor, primary monitor, right monitor (laptop); slots
// are cut with 4-pixel gaps.
var (
	tLeft    = geom.Rect{X: -1440, Y: -402, W: 1440, H: 2560}
	tPrimary = geom.Rect{X: 0, Y: 0, W: 2560, H: 1440}
	tRight   = geom.Rect{X: 2560, Y: 0, W: 2560, H: 1600}
	tMons    = []geom.Rect{tLeft, tPrimary, tRight}
)

func TestPopupCandidate(t *testing.T) {
	ok := WinInfo{Visible: true, Class: "Chrome_WidgetWin_1"}
	cases := []struct {
		name          string
		w             WinInfo
		owned, isMain bool
		want          bool
	}{
		{"popup window (title still empty)", ok, false, false, true},
		{"main window", ok, false, true, false},
		{"owned (bubble, menu)", ok, true, false, false},
		{"tool window", WinInfo{Visible: true, Class: "Chrome_WidgetWin_1", ExStyle: WSExToolWindow}, false, false, false},
		{"hidden window", WinInfo{Class: "Chrome_WidgetWin_1"}, false, false, false},
		{"another window class", WinInfo{Visible: true, Class: "Chrome_WidgetWin_0"}, false, false, false},
	}
	for _, c := range cases {
		if got := PopupCandidate(c.w, c.owned, c.isMain); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestPlanPopup(t *testing.T) {
	slot := geom.Rect{X: 2560, W: 637, H: 1552}
	big := geom.Rect{X: 2560, W: 759, H: 1552} // does not fit the slot; frame read back after the placement
	other := geom.Rect{X: 3201, W: 637, H: 1552}
	cases := []struct {
		name               string
		o                  Observe
		placedSlot, placed *geom.Rect
		want               PopupPlan
	}{
		{"never placed", Observe{Frame: geom.Rect{X: -1193, Y: -402, W: 759, H: 1249}}, nil, nil, PopupNow},
		{"in the slot", Observe{Frame: slot}, &slot, &slot, PopupInPlace},
		{"does not fit, at the position of the last placement", Observe{Frame: big}, &slot, &big, PopupInPlace},
		{"instance changed slots", Observe{Frame: slot}, &other, &other, PopupNow},
		{"dragged away", Observe{Frame: geom.Rect{X: 100, Y: 100, W: 637, H: 1552}}, &slot, &slot, PopupLater},
		{"minimized", Observe{Iconic: true, Frame: slot}, &slot, &slot, PopupLater},
		{"maximized", Observe{Zoomed: true, Frame: tRight}, &slot, &slot, PopupLater},
	}
	for _, c := range cases {
		if got := PlanPopup(c.o, slot, c.placedSlot, c.placed); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// Normal window that does not fit the slot: the overhang must not land on another monitor (above all the primary),
// then covers as little as possible of other slots on the same monitor; reaching outside the desktop is free.
func TestPopupRect(t *testing.T) {
	cases := []struct {
		name string
		slot geom.Rect
		size geom.Size
		mons []geom.Rect
		want geom.Rect
	}{
		{"fits", geom.Rect{X: 2560, W: 637, H: 1552}, geom.Size{W: 637, H: 1552}, tMons, geom.Rect{X: 2560, W: 637, H: 1552}},
		{"right monitor slot 1: the primary is on the left, reach out to the right", geom.Rect{X: 2560, W: 637, H: 1552}, geom.Size{W: 759, H: 1552}, tMons, geom.Rect{X: 2560, W: 759, H: 1552}},
		{"right monitor slot 4: reach out of the desktop to the right, do not cover slot 3", geom.Rect{X: 4483, W: 637, H: 1552}, geom.Size{W: 759, H: 1552}, tMons, geom.Rect{X: 4483, W: 759, H: 1552}},
		{"right monitor slot 2: slots of the same monitor on both sides, align left", geom.Rect{X: 3201, W: 637, H: 1552}, geom.Size{W: 759, H: 1552}, tMons, geom.Rect{X: 3201, W: 759, H: 1552}},
		{"left monitor slot 6: the primary is on the right, reach out to the left", geom.Rect{X: -718, Y: -402, W: 718, H: 1254}, geom.Size{W: 759, H: 1249}, tMons, geom.Rect{X: -759, Y: -402, W: 759, H: 1249}},
		{"left monitor slot 5: reach out of the desktop to the left", geom.Rect{X: -1440, Y: -402, W: 718, H: 1254}, geom.Size{W: 759, H: 1249}, tMons, geom.Rect{X: -1481, Y: -402, W: 759, H: 1249}},
		{"left monitor slot 7, too high: both sides equal, align top", geom.Rect{X: -1440, Y: 856, W: 718, H: 1254}, geom.Size{W: 718, H: 1300}, tMons, geom.Rect{X: -1440, Y: 856, W: 718, H: 1300}},
		{"left monitor slot 8, too wide and too high: to the left and down", geom.Rect{X: -718, Y: 856, W: 718, H: 1254}, geom.Size{W: 759, H: 1300}, tMons, geom.Rect{X: -759, Y: 856, W: 759, H: 1300}},
		{"off-screen development slot", geom.Rect{X: -20000, W: 637, H: 1552}, geom.Size{W: 759, H: 1552}, tMons, geom.Rect{X: -20000, W: 759, H: 1552}},
		{"no monitor information", geom.Rect{X: -718, Y: -402, W: 718, H: 1254}, geom.Size{W: 759, H: 1249}, nil, geom.Rect{X: -718, Y: -402, W: 759, H: 1249}},
	}
	for _, c := range cases {
		if got := PopupRect(c.slot, c.size, c.mons); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// placePopup: pick the top left corner by the current size and request the slot size (one attempt, no retries, since
// a normal window cannot reach that width). A window that really does not fit (minimum width) is mostly right at the
// first attempt; one that does fit is put back into the slot at the reachable size (with retries).
func TestPlacePopup(t *testing.T) {
	mons := func() []geom.Rect { return tMons }
	left6 := geom.Rect{X: -718, Y: -402, W: 718, H: 1254}
	right1 := geom.Rect{X: 2560, W: 637, H: 1552}
	type call struct {
		try bool // request with a single attempt
		r   geom.Rect
	}
	cases := []struct {
		name      string
		slot, cur geom.Rect
		minW      int // minimum window width
		scale     int // width Chrome adds from the suggested rectangle when the first placement crosses to a monitor with another DPI (0: no crossing)
		want      geom.Rect
		calls     []call
	}{
		{"normal window (minimum width 758) in the right column of the left monitor: to the left, right at the first attempt", left6, geom.Rect{X: -1192, Y: -402, W: 759, H: 1247}, 758, 0,
			geom.Rect{X: -759, Y: -402, W: 758, H: 1254}, []call{{true, geom.Rect{X: -759, Y: -402, W: 718, H: 1254}}}}, // within 1 pixel of PopupRect it is not placed again
		{"normal window in the left column of the right monitor: to the right, right at the first attempt", right1, geom.Rect{X: 3000, W: 759, H: 1500}, 759, 0,
			geom.Rect{X: 2560, W: 759, H: 1552}, []call{{true, right1}}},
		{"small popup: fits", left6, geom.Rect{X: -1192, Y: -402, W: 705, H: 1247}, 0, 0, left6, []call{{true, left6}}},
		{"opened very wide by its features but can shrink: put back into the slot", left6, geom.Rect{X: 0, Y: 0, W: 1000, H: 700}, 0, 0,
			left6, []call{{true, geom.Rect{X: -774, Y: -402, W: 718, H: 1254}}, {false, left6}}},
		{"follows from a higher slot on the right monitor to the right column of the left: position by the slot height, right at the first attempt", left6, geom.Rect{X: 2560, W: 758, H: 1552}, 758, 0,
			geom.Rect{X: -758, Y: -402, W: 758, H: 1254}, []call{{true, geom.Rect{X: -758, Y: -402, W: 718, H: 1254}}}},
		{"comes from another monitor, size read back enlarged by DPI: request the slot size once more on the target monitor", left6, geom.Rect{X: 3000, W: 759, H: 1247}, 758, 100,
			geom.Rect{X: -759, Y: -402, W: 758, H: 1254}, []call{{true, geom.Rect{X: -759, Y: -402, W: 718, H: 1254}}, {true, geom.Rect{X: -759, Y: -402, W: 718, H: 1254}}}},
	}
	for _, c := range cases {
		var calls []call
		first := true
		move := func(try bool) func(uintptr, geom.Rect) geom.Rect {
			return func(h uintptr, r geom.Rect) geom.Rect {
				if h != 7 {
					t.Errorf("placed window %d", h)
				}
				calls = append(calls, call{try, r})
				w := max(r.W, c.minW)
				if first {
					w += c.scale
				}
				first = false
				return geom.Rect{X: r.X, Y: r.Y, W: w, H: r.H}
			}
		}
		fr := placePopup(7, c.slot, c.cur, mons, move(true), move(false))
		if fr != c.want || len(calls) != len(c.calls) {
			t.Errorf("%s: %v, placements %v; want %v, placements %v", c.name, fr, calls, c.want, c.calls)
			continue
		}
		for i := range calls {
			if calls[i] != c.calls[i] {
				t.Errorf("%s: placement %d is %v, want %v", c.name, i+1, calls[i], c.calls[i])
			}
		}
	}
}

// Stacked windows: all windows of an instance with several browser windows (main or popup does not matter), plus
// single windows larger than the slot; not an instance with a single window that fits; never windows without the
// stacked shape (maximized, stretched).
func TestStackedWindows(t *testing.T) {
	got := StackedWindows(map[uint32][]uintptr{
		5: {0x20, 0x10}, // popup window above, main window below
		6: {0x30},       // main window only
		7: {0x40},       // only a normal window that does not fit is left after the main window closed
		8: {0x50, 0x51, 0x52},
		9: {0x60, 0x61}, // main window maximized (0x61), popup window still in the slot
	}, func(h uintptr) bool { return h == 0x40 }, func(h uintptr) bool { return h != 0x61 })
	want := map[uintptr]bool{0x20: true, 0x10: true, 0x40: true, 0x50: true, 0x51: true, 0x52: true, 0x60: true}
	if len(got) != len(want) {
		t.Fatalf("stacked windows %v, want %v", got, want)
	}
	for h := range want {
		if !got[h] {
			t.Errorf("missing 0x%X: %v", h, got)
		}
	}
}

// The rectangle a stacked window occupies is clipped to its slot: the part reaching into the neighboring slot does
// not count.
func TestStackedFrame(t *testing.T) {
	slots := []geom.Slot{
		{No: 1, Rect: geom.Rect{X: 2560, W: 637, H: 1552}},
		{No: 2, Rect: geom.Rect{X: 3201, W: 637, H: 1552}},
	}
	cases := []struct {
		name string
		f    geom.Rect
		want geom.Rect
	}{
		{"normal window in slot 1, about 18.5% into slot 2", geom.Rect{X: 2560, W: 759, H: 1552}, slots[0].Rect},
		{"aligned to the right of slot 2, reaching left into slot 1", geom.Rect{X: 3079, W: 759, H: 1552}, slots[1].Rect},
		{"in no slot", geom.Rect{X: 100, Y: 100, W: 637, H: 1552}, geom.Rect{X: 100, Y: 100, W: 637, H: 1552}},
	}
	for _, c := range cases {
		if got := StackedFrame(c.f, slots); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
		for _, sl := range slots {
			if got := StackedFrame(c.f, slots); sl.Rect != c.want && geom.Occupies(got, sl.Rect) {
				t.Errorf("%s: still occupies slot %d after clipping", c.name, sl.No)
			}
		}
	}
}

// All windows of an instance are positioned by geometry (PlaceMain works like popup windows and does not tell the
// main window from one left after it closed). A window that fits is placed into the slot in one go. A normal window
// (minimum width 758) in the right column of the left monitor reaches out to the left, not onto the primary monitor,
// instead of being forced to the slot's top left and retried because the size read back differs. For a maximized or
// stretched window the first position uses the upper bound of a normal window's minimum width, so it does not land in
// a neighboring slot or on another monitor first.
func TestPlaceMain(t *testing.T) {
	mons := func() []geom.Rect { return tMons }
	left6 := geom.Rect{X: -718, Y: -402, W: 718, H: 1254}
	right1 := geom.Rect{X: 2560, W: 637, H: 1552}
	type call struct {
		r     geom.Rect
		tries int
	}
	cases := []struct {
		name      string
		slot, cur geom.Rect
		minW      int
		scale     int // width Chrome adds from the suggested rectangle when the first placement crosses to a monitor with another DPI (0: no crossing)
		want      geom.Rect
		calls     []call
	}{
		{"app window dragged away: placed into the slot", left6, geom.Rect{X: 100, Y: 100, W: 718, H: 1254}, 0, 0, left6, []call{{left6, 1}}},
		{"app window back from the primary, size read back enlarged by DPI: request the slot size again on the target monitor", left6, geom.Rect{X: 100, Y: 100, W: 718, H: 1254}, 0, 100,
			left6, []call{{left6, 1}, {left6, 1}}},
		{"app window minimized (a small off-screen rectangle is read)", left6, geom.Rect{X: -32000, Y: -32000, W: 160, H: 28}, 0, 0, left6, []call{{left6, 1}}},
		{"app window on the right monitor stretched over two slots: put back into the slot", right1, geom.Rect{X: 2560, W: 1278, H: 1552}, 0, 0, right1, []call{{right1, 1}}},
		{"app window maximized over the left monitor: the first placement avoids the neighboring slot, then back into the slot", left6, tLeft, 0, 0, left6,
			[]call{{geom.Rect{X: -774, Y: -402, W: 718, H: 1254}, 1}, {left6, 5}}},
		{"normal window dragged away: to the left, right at the first attempt", left6, geom.Rect{X: 100, Y: 100, W: 758, H: 1254}, 758, 0,
			geom.Rect{X: -758, Y: -402, W: 758, H: 1254}, []call{{geom.Rect{X: -758, Y: -402, W: 718, H: 1254}, 1}}},
		{"normal window maximized over the left monitor: to the left, not onto the primary", left6, tLeft, 758, 0,
			geom.Rect{X: -758, Y: -402, W: 758, H: 1254}, []call{{geom.Rect{X: -774, Y: -402, W: 718, H: 1254}, 1}, {geom.Rect{X: -758, Y: -402, W: 758, H: 1254}, 5}}},
		{"small popup: fits", left6, geom.Rect{X: 100, Y: 100, W: 705, H: 1247}, 0, 0, left6, []call{{left6, 1}}},
	}
	for _, c := range cases {
		var calls []call
		move := func(tries int) func(uintptr, geom.Rect) geom.Rect {
			return func(h uintptr, r geom.Rect) geom.Rect {
				w := max(r.W, c.minW)
				if len(calls) == 0 {
					w += c.scale
				}
				calls = append(calls, call{r, tries})
				return geom.Rect{X: r.X, Y: r.Y, W: w, H: r.H}
			}
		}
		fr := placePopup(7, c.slot, c.cur, mons, move(1), move(5))
		if fr != c.want || len(calls) != len(c.calls) {
			t.Errorf("%s: %v, placements %v; want %v, placements %v", c.name, fr, calls, c.want, c.calls)
			continue
		}
		for i := range calls {
			if calls[i] != c.calls[i] {
				t.Errorf("%s: placement %d is %v, want %v", c.name, i+1, calls[i], c.calls[i])
			}
			if c.slot == left6 && geom.Intersect(calls[i].r, tPrimary).Area() > 0 {
				t.Errorf("%s: placement %d reaches onto the primary monitor %v", c.name, i+1, calls[i].r)
			}
		}
	}
}

// Right monitor with 4 slots of 637×1552 (physical pixels, 4-pixel gaps).
var tRightSlots = []geom.Slot{
	{No: 1, Rect: geom.Rect{X: 2560, Y: 0, W: 637, H: 1552}},
	{No: 2, Rect: geom.Rect{X: 3201, Y: 0, W: 637, H: 1552}},
	{No: 3, Rect: geom.Rect{X: 3842, Y: 0, W: 637, H: 1552}},
	{No: 4, Rect: geom.Rect{X: 4483, Y: 0, W: 637, H: 1552}},
}

// Stacked shape: not maximized, in a slot, no larger than "the larger of slot width and minimum width of a normal
// window × slot height"; a maximized or stretched window is not.
func TestStackShape(t *testing.T) {
	slots := tRightSlots
	maxed := geom.Rect{X: 2560, Y: 0, W: 2560, H: 1552} // maximized over the whole right monitor (work area)
	cases := []struct {
		name   string
		f      geom.Rect
		zoomed bool
		want   bool
	}{
		{"app window in a slot", slots[0].Rect, false, true},
		{"minimum width of a normal window (758)", geom.Rect{X: 2560, W: 758, H: 1552}, false, true},
		{"normal window aligned to the right of slot 4, reaching left", geom.Rect{X: 4362, W: 758, H: 1552}, false, true},
		{"maximized over the whole right monitor", maxed, true, false},
		{"maximized, even with the size of a slot", slots[1].Rect, true, false},
		{"stretched over two slots (not maximized)", geom.Rect{X: 2560, W: 1278, H: 1552}, false, false},
		{"stretched higher than the slot", geom.Rect{X: 3201, W: 637, H: 1600}, false, false},
		{"in no slot", geom.Rect{X: 100, W: 637, H: 1552}, false, false},
	}
	for _, c := range cases {
		if got := StackShape(c.f, c.zoomed, slots); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestOversized(t *testing.T) {
	slots := tRightSlots
	cases := []struct {
		name   string
		f      geom.Rect
		zoomed bool
		want   bool
	}{
		{"app window in a slot", slots[0].Rect, false, false},
		{"normal window wider than the slot", geom.Rect{X: 2560, W: 759, H: 1552}, false, true},
		{"across two slots, not larger than a slot", geom.Rect{X: 2860, W: 637, H: 1552}, false, false},
		{"in no slot", geom.Rect{X: 100, W: 2000, H: 1552}, false, false},
		// A single-window instance the user maximized or stretched must not count as stacked and occupy one slot only
		{"maximized over the whole right monitor", geom.Rect{X: 2560, W: 2560, H: 1552}, true, false},
		{"stretched over two slots", geom.Rect{X: 2560, W: 1278, H: 1552}, false, false},
		{"higher than the slot", geom.Rect{X: 3201, W: 637, H: 1600}, false, false},
	}
	for _, c := range cases {
		if got := Oversized(c.f, c.zoomed, slots); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// Windows the browser opens for the user: undocked DevTools (English and Chinese titles, the devtools:// URL before
// loading) and topmost windows such as picture-in-picture.
func TestUserWindow(t *testing.T) {
	w := func(title string, ex uint32) WinInfo {
		return WinInfo{Visible: true, Class: "Chrome_WidgetWin_1", Title: title, ExStyle: ex}
	}
	cases := []struct {
		name string
		w    WinInfo
		want bool
	}{
		{"DevTools (English)", w("DevTools - localhost:5181/", 0), true},
		{"DevTools (Chinese)", w("开发者工具 - localhost:5181/", 0), true},
		{"DevTools (before loading)", w("devtools://devtools/bundled/devtools_app.html", 0), true},
		{"picture-in-picture (topmost)", w("Picture in picture", wsExTopmost), true},
		{"page popup (title still empty)", w("", 0), false},
		{"page popup", w("Example page", 0), false},
		{"title contains DevTools but does not start with it", w("About DevTools", 0), false},
	}
	for _, c := range cases {
		if got := UserWindow(c.w); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// Classification of new windows: recognize browser windows first, then exclude DevTools / picture-in-picture and
// those that appeared during Hold.
func TestClassifyNew(t *testing.T) {
	page := WinInfo{Visible: true, Class: "Chrome_WidgetWin_1"}
	devtools := WinInfo{Visible: true, Class: "Chrome_WidgetWin_1", Title: "DevTools - localhost:5181/"}
	cases := []struct {
		name                string
		w                   WinInfo
		owned, isMain, hold bool
		want                PopupKind
	}{
		{"page popup", page, false, false, false, PopupStack},
		{"main window", page, false, true, false, NotPopup},
		{"bubble", page, true, false, false, NotPopup},
		{"DevTools", devtools, false, false, false, PopupUser},
		{"DevTools during Hold", devtools, false, false, true, PopupUser},
		{"page popup during Hold", page, false, false, true, PopupHeld},
		{"bubble during Hold", page, true, false, true, NotPopup},
	}
	for _, c := range cases {
		if got := ClassifyNew(c.w, c.owned, c.isMain, c.hold); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// The instance's window (not found yet while starting, or closed, such as a popup window left after the main window
// closed) is picked by geometry: skip windows that are left alone (DevTools, picture-in-picture, those that appeared
// during Hold), prefer one in the instance's slot and not minimized, then one not minimized, then the first
// manageable one; none when only windows that are left alone remain.
func TestPickWindow(t *testing.T) {
	cases := []struct {
		name                 string
		inSlot, iconic, skip []bool
		want                 int
	}{
		{"only a popup window left", []bool{true}, []bool{false}, []bool{false}, 0},
		{"DevTools above, popup window below", []bool{true, true}, []bool{false, false}, []bool{true, false}, 1},
		{"window from Hold in the slot and above", []bool{true, true}, []bool{false, false}, []bool{true, false}, 1},
		{"dragged-away popup window above, the one in the slot below", []bool{false, true}, []bool{false, false}, []bool{false, false}, 1},
		{"none in the slot: first one not minimized", []bool{false, false}, []bool{true, false}, []bool{false, false}, 1},
		{"all minimized: first manageable one", []bool{false, false}, []bool{true, true}, []bool{true, false}, 1},
		{"only DevTools left", []bool{true}, []bool{false}, []bool{true}, -1},
		{"no windows", nil, nil, nil, -1},
	}
	for _, c := range cases {
		got := PickWindow(len(c.skip), func(i int) bool { return c.inSlot[i] }, func(i int) bool { return c.iconic[i] },
			func(i int) bool { return c.skip[i] })
		if got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}

func TestPickMain(t *testing.T) {
	cases := []struct {
		name       string
		hwnds      []uintptr
		user       []bool
		registered uintptr
		want       int
	}{
		{"popup window above, registered main window below", []uintptr{0x20, 0x10}, []bool{false, false}, 0x10, 1},
		{"registered window closed", []uintptr{0x20}, []bool{false}, 0x10, 0},
		{"nothing registered", []uintptr{0x20, 0x10}, []bool{false, false}, 0, 0},
		{"nothing registered, DevTools above", []uintptr{0x20, 0x10}, []bool{true, false}, 0, 1},
		{"only DevTools", []uintptr{0x20}, []bool{true}, 0, 0},
		{"no windows", nil, nil, 0x10, -1},
	}
	for _, c := range cases {
		if got := PickMain(c.hwnds, c.user, c.registered); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}
