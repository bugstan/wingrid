package ui

import (
	"math"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bugstan/wingrid/internal/geom"
)

// fakeMeasure: a Western character is half the font size wide, a Chinese one the full font size (times the scale).
type fakeMeasure struct{ scale float64 }

func (m fakeMeasure) TextWidth(f FontKind, s string) int {
	w := 0.0
	for _, r := range s {
		if IsCJK(r) {
			w += 2 * FontSpec[f].Size / 2
		} else {
			w += FontSpec[f].Size / 2
		}
	}
	return int(math.Round(w * m.scale))
}

const longOwner = "an owner name that is far too long for its column"

func demoSnap() Snapshot {
	r := func(x, y, w, h int) geom.Rect { return geom.Rect{X: x, Y: y, W: w, H: h} }
	return Snapshot{
		ServeUptime: 3*time.Hour + 5*time.Minute,
		Slots: []SlotView{
			{No: 1, Monitor: "right", Rect: r(2560, 0, 853, 1392), Kind: KindInstance},
			{No: 2, Monitor: "right", Rect: r(3413, 0, 853, 1392), Kind: KindInstance},
			{No: 3, Monitor: "right", Rect: r(4266, 0, 854, 1392), Kind: KindFree},
			{No: 4, Monitor: "portrait", Rect: r(-1440, 0, 720, 1280), Kind: KindUser},
			{No: 5, Monitor: "portrait", Rect: r(-720, 0, 720, 1280), Kind: KindHold},
			{No: 6, Monitor: "portrait", Rect: r(-1440, 1280, 720, 1280), Kind: KindBad},
			{No: 7, Monitor: "portrait", Rect: r(-720, 1280, 720, 1280), Kind: KindFree},
		},
		Instances: []InstView{
			{Port: 9534, Slot: 1, Owner: "agentA", Status: "running", Version: "Chrome/131.0.6778.108", Uptime: time.Hour},
			{Port: 9535, Slot: 2, Owner: longOwner, Status: "idle", Uptime: time.Minute},
		},
		Locks:   []LockView{{Name: "rec", Holder: "9534 agentA", Queue: 2}, {Name: "site-74"}},
		Notices: []string{"a", "b", "c", "d"},
		// All monitors: portrait on the left, primary (not open) in the center, right on the right
		Screens: []ScreenView{
			{Device: "right", Rect: r(2560, 0, 2560, 1392), Caption: "Right · AUO · 240Hz", Name: `Right · AUO (16", built-in, DISPLAY1)`},
			{Device: "primary", Rect: r(0, 0, 2560, 1392), Caption: "Center · AOC M27Q100 · 120Hz", Name: `Center · AOC M27Q100 (27", primary, DISPLAY5)`, Primary: true, Yielded: true},
			{Device: "portrait", Rect: r(-1440, 0, 1440, 2560), Caption: "Left · PDA S27A1-B27C2 · 120Hz", Name: `Left · PDA S27A1-B27C2 (27", DISPLAY9)`},
		},
	}
}

func TestFormatDur(t *testing.T) {
	for d, want := range map[time.Duration]string{
		-time.Second:                   "0s",
		45 * time.Second:               "45s",
		12*time.Minute + 5*time.Second: "12m",
		3*time.Hour + 5*time.Minute:    "3h 05m",
		50 * time.Hour:                 "2d 2h",
	} {
		if got := FormatDur(d); got != want {
			t.Errorf("FormatDur(%v) = %q; want %q", d, got, want)
		}
	}
	if ShortVersion("Chrome/131.0.1") != "131.0.1" || ShortVersion("131") != "131" {
		t.Error("ShortVersion")
	}
}

func TestResolveDark(t *testing.T) {
	cases := []struct {
		v    uint32
		ok   bool
		want bool
	}{
		{0, true, true},
		{1, true, false},
		{0, false, false}, // light if it could not be read
	}
	for _, c := range cases {
		if got := ResolveDark(c.v, c.ok); got != c.want {
			t.Errorf("ResolveDark(%v,%v) = %v", c.v, c.ok, got)
		}
	}
}

func TestThemePalette(t *testing.T) {
	l, d := PaletteFor(false, false), PaletteFor(true, false)
	if luminance(l.Bg) < 0.8 || luminance(d.Bg) > 0.1 {
		t.Errorf("wrong background: light %v dark %v", l.Bg, d.Bg)
	}
	if luminance(l.Text) > 0.1 || luminance(d.Text) < 0.9 {
		t.Errorf("wrong text color: light %v dark %v", l.Text, d.Text)
	}
	if l.Bg.A != 255 || PaletteFor(false, true).Bg.A != 0 || PaletteFor(true, true).Bg.A != 0 {
		t.Error("the background should be fully transparent with the backdrop material and opaque without it")
	}
	// Text on the accent color: white on dark blue in the light theme, black on light blue in the dark theme
	if l.OnColor(l.Instance) != rgb(255, 255, 255) || d.OnColor(d.Instance) != rgb(0, 0, 0) {
		t.Error("wrong OnColor contrast color")
	}
	if l.OnColor(l.Free) != l.Text {
		t.Error("translucent fills should use the primary text color")
	}
}

func TestKindAndStatusColor(t *testing.T) {
	p := PaletteFor(false, false)
	seen := map[RGBA]string{}
	for _, k := range kindOrder {
		c := p.KindColor(k)
		if o, dup := seen[c]; dup {
			t.Errorf("%s and %s have the same color", k, o)
		}
		seen[c] = k
	}
	if p.KindColor("unknown") != p.Free {
		t.Error("an unknown state should be colored as free")
	}
	for s, want := range map[string]RGBA{
		"Running": p.Green, "Unregistered (running)": p.Green, "": p.Green, "Idle 3 min": p.Grey, "Starting": p.Amber, "In use": p.Green, "2 waiting": p.Amber,
		"Error: pipe broken": p.Red, "Failed to start": p.Red, "Viewing in foreground": p.Accent, "???": p.Grey,
		"运行": p.Green, "未登记（运行）": p.Green, "空闲 3 分钟": p.Grey, "启动中": p.Amber,
		"异常：管道已断": p.Red, "前台查看中": p.Accent,
	} {
		if got := p.StatusColor(s, false); got != want {
			t.Errorf("StatusColor(%q) = %v; want %v", s, got, want)
		}
	}
	if p.StatusColor("Running", true) != p.Hold || p.StatusColor("运行", true) != p.Hold {
		t.Error("a held instance should be purple")
	}
}

func TestSplitRuns(t *testing.T) {
	got := SplitRuns("格子2 代理A（9534）")
	want := []TextRun{{"格子", true}, {"2 ", false}, {"代理", true}, {"A", false}, {"（", true}, {"9534", false}, {"）", true}}
	if len(got) != len(want) {
		t.Fatalf("SplitRuns = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("run %d is %v; want %v", i, got[i], want[i])
		}
	}
	if SplitRuns("") != nil {
		t.Error("an empty string should have no runs")
	}
}

func TestFitText(t *testing.T) {
	m := fakeMeasure{1}
	if FitText(m, FontBody, "abc", 100) != "abc" {
		t.Error("text that fits should not be truncated")
	}
	s := FitText(m, FontBody, "abcdefghijklmnop", 40) // 6.5 pixels per character
	if !strings.HasSuffix(s, "…") || m.TextWidth(FontBody, s) > 40 {
		t.Errorf("truncated to %q, width %d", s, m.TextWidth(FontBody, s))
	}
	// One more character would not fit
	n := len([]rune(s)) - 1
	if m.TextWidth(FontBody, "abcdefghijklmnop"[:n+1]+"…") <= 40 {
		t.Error("not the longest prefix that fits")
	}
	if FitText(m, FontBody, "中文很长很长", 1) != "…" || FitText(m, FontBody, "x", 0) != "" {
		t.Error("wrong truncation at very small widths")
	}
}

func opsText(lay Layout) []string {
	var out []string
	for _, op := range lay.Ops {
		if op.Kind == OpText {
			out = append(out, op.Text)
		}
	}
	return out
}

func TestLayoutSections(t *testing.T) {
	for _, scale := range []float64{1, 1.5} {
		m := fakeMeasure{scale}
		lay := BuildLayout(demoSnap(), PaletteFor(false, false), scale, m)
		px := func(v float64) float64 { return math.Round(v * scale) }
		if lay.W != int(px(popW)) {
			t.Errorf("scale %v: width %d", scale, lay.W)
		}
		names := []string{"slots", "instances", "locks", "notices"}
		if len(lay.Sections) != len(names) {
			t.Fatalf("sections %v", lay.Sections)
		}
		inner := map[string]float64{
			"instances": 2 * (px(instRowH) + 2*px(instDetailH)),
			"locks":     2 * px(lockRowH), // recording is always shown, plus site-74 from the snapshot
			"notices":   3 * px(noteRowH), // only the latest 3 are shown
		}
		prevBottom := 0.0
		for i, s := range lay.Sections {
			if s.Name != names[i] {
				t.Errorf("section %d is %s", i, s.Name)
			}
			if want, ok := inner[s.Name]; ok && s.R.H != want+2*px(cardPad) {
				t.Errorf("scale %v: %s has height %v; want %v", scale, s.Name, s.R.H, want+2*px(cardPad))
			}
			if s.R.Y < prevBottom {
				t.Errorf("%s overlaps the previous section", s.Name)
			}
			prevBottom = s.R.Bottom()
			if s.R.X != px(pad) || s.R.Right() != float64(lay.W)-px(pad) {
				t.Errorf("%s has horizontal position %v", s.Name, s.R)
			}
		}
		if float64(lay.H) != prevBottom+px(pad) {
			t.Errorf("total height %d, bottom of the last section %v", lay.H, prevBottom)
		}
		// All operations are inside the window
		for _, op := range lay.Ops {
			if op.R.X < 0 || op.R.Y < 0 || op.R.Right() > float64(lay.W)+0.01 || op.R.Bottom() > float64(lay.H)+0.01 {
				t.Errorf("operation out of bounds: %+v", op)
			}
			if op.Kind == OpText && m.TextWidth(op.Font, op.Text) > int(op.R.W) {
				t.Errorf("text %q is wider than %v", op.Text, op.R.W)
			}
		}
	}
}

func TestLayoutText(t *testing.T) {
	lay := BuildLayout(demoSnap(), PaletteFor(true, true), 1, fakeMeasure{1})
	txt := strings.Join(opsText(lay), "|")
	for _, want := range []string{"wingrid", "Up 3h 05m", "Instances (2)", "Slot 1", "agentA", "9534", "131.0.6778.108",
		"Recording", "site-74", "2 waiting", "Free", "b", "c", "d", "Left", "S27A1-B27C2", "Right", "AUO", "240Hz", "Center", "AOC M27Q100", "Primary · not open", "User", "Held", "Error"} {
		if !strings.Contains("|"+txt+"|", "|"+want+"|") {
			t.Errorf("missing text %q: %s", want, txt)
		}
	}
	if strings.Contains("|"+txt+"|", "|a|") {
		t.Error("old notices beyond 3 should be dropped")
	}
	if strings.Contains("|"+txt+"|", "|site-65|") {
		t.Error("a lock missing from the snapshot should not be shown")
	}
	if strings.Contains(txt, longOwner) || !strings.Contains(txt, longOwner[:6]) {
		t.Error("a long owner name should be truncated")
	}
	if strings.Contains(txt, "Yielded") {
		t.Error("the legend should only list states that occur")
	}
	empty := BuildLayout(Snapshot{}, PaletteFor(false, false), 1, fakeMeasure{1})
	et := strings.Join(opsText(empty), "|")
	for _, want := range []string{"No slots", "No instances", "No notices"} {
		if !strings.Contains(et, want) {
			t.Errorf("empty snapshot: missing %q", want)
		}
	}
}

func TestGridSquares(t *testing.T) {
	s := demoSnap()
	lay := BuildLayout(s, PaletteFor(false, false), 1, fakeMeasure{1})
	sq := lay.Slots
	card := lay.Sections[0].R
	for i, r := range sq {
		if r.W <= 0 || r.H <= 0 || r.X < card.X || r.Right() > card.Right() || r.Y < card.Y || r.Bottom() > card.Bottom() {
			t.Errorf("square of slot %d %v is not inside the card %v", i+1, r, card)
		}
	}
	// The portrait monitor (smaller X) comes first; the 3 slots of the right one share a row from left to right, the portrait one is 2x2
	if !(sq[3].Right() < sq[0].X) {
		t.Error("the portrait monitor should be left of the right one")
	}
	if sq[0].Y != sq[1].Y || sq[1].Y != sq[2].Y || !(sq[0].X < sq[1].X && sq[1].X < sq[2].X) {
		t.Errorf("the three slots of the right monitor should share a row: %v %v %v", sq[0], sq[1], sq[2])
	}
	if sq[3].Y != sq[4].Y || sq[5].Y != sq[6].Y || sq[3].X != sq[5].X || sq[4].X != sq[6].X || !(sq[5].Y > sq[3].Y) {
		t.Errorf("the portrait monitor should be 2x2: %v %v %v %v", sq[3], sq[4], sq[5], sq[6])
	}
	// Uniform scale: slots of the portrait monitor (720x1280) are shorter than those of the right one (853x1392)
	if !(sq[3].H < sq[0].H) {
		t.Error("all monitors should use the same scale")
	}
	if sq[0].H > gridMaxH || sq[3].H+sq[5].H > gridMaxH {
		t.Error("the slot diagram exceeds its maximum height")
	}
	// Squares have a gap and do not overlap
	if sq[1].X-sq[0].Right() < 1 {
		t.Error("no gap between adjacent squares")
	}
	// Square colors follow the state
	for i, r := range sq {
		found := false
		for _, op := range lay.Ops {
			if op.Kind == OpFill && op.R == r && op.Color == PaletteFor(false, false).KindColor(s.Slots[i].Kind) {
				found = true
			}
		}
		if !found {
			t.Errorf("slot %d is not colored as %s", i+1, s.Slots[i].Kind)
		}
	}
}

func TestDisplayLocks(t *testing.T) {
	got := DisplayLocks([]LockView{{Name: "x", Holder: "h"}, {Name: "site-74", Holder: "p", Queue: 1}})
	names := []string{}
	for _, l := range got {
		names = append(names, l.Name)
	}
	if strings.Join(names, ",") != "rec,x,site-74" || got[2].Holder != "p" || got[0].Holder != "" {
		t.Errorf("DisplayLocks = %+v", got)
	}
	if LockLabel("rec") != "Recording" || LockLabel("site-65") != "site-65" || LockLabel("site-80") != "site-80" || LockLabel("zz") != "zz" {
		t.Error("LockLabel")
	}
}

func TestBuildMenu(t *testing.T) {
	s := demoSnap()
	s.Instances[1].Hold = true
	s.Instances[1].Keep = true
	s.Instances[0].Owner = "A&B"
	items, cmds := BuildMenu(s)
	labels := []string{}
	for _, it := range items {
		labels = append(labels, it.Label)
	}
	want := "Slot 1 A&&B 9534|Slot 2 " + longOwner + " 9535||Monitors|Auto cleanup||Pause auto-restore for all|Resume auto-restore for all|Restore all|Clean up leftover instances||Open log|Open data directory||Quit"
	if got := strings.Join(labels, "|"); got != want {
		t.Errorf("menu\n%s\nwant\n%s", got, want)
	}
	// Instance submenu: pause auto-restore (checked if Hold), view in foreground, separator, close
	sub0, sub1 := items[0].Sub, items[1].Sub
	if len(sub0) != 8 || sub0[4].Checked || sub0[4].Cmd != (Cmd{Kind: CmdHold, Port: 9534}) ||
		sub0[5].Cmd != (Cmd{Kind: CmdPeek, Port: 9534}) || !sub0[6].Separator || sub0[7].Cmd != (Cmd{Kind: CmdClose, Port: 9534}) {
		t.Errorf("instance submenu %+v", sub0)
	}
	if !sub1[4].Checked || sub1[4].Cmd != (Cmd{Kind: CmdRelease, Port: 9535}) {
		t.Errorf("clicking a held instance should resume auto-restore: %+v", sub1[4])
	}
	if sub0[3].Checked || !sub0[3].Cmd.Keep || !sub1[3].Checked || sub1[3].Cmd.Keep {
		t.Fatal("the keep switch does not toggle independently")
	}
	// Monitors: all monitors from left to right; "Open" for the primary monitor that is not open, the others can be yielded
	mon := items[3].Sub
	if len(mon) != 3 || mon[0].Label != `Yield Left · PDA S27A1-B27C2 (27", DISPLAY9)` || mon[0].Cmd != (Cmd{Kind: CmdYield, Monitor: "portrait"}) ||
		mon[1].Label != `Open primary monitor Center · AOC M27Q100 (27", primary, DISPLAY5)` || mon[1].Checked || mon[1].Cmd != (Cmd{Kind: CmdReclaim, Monitor: "primary"}) ||
		mon[2].Label != `Yield Right · AUO (16", built-in, DISPLAY1)` || mon[2].Cmd != (Cmd{Kind: CmdYield, Monitor: "right"}) {
		t.Errorf("monitor submenu %+v", mon)
	}
	// "Reclaim" (checked) for a yielded monitor; a primary monitor that was opened can be yielded again
	s.Screens[2].Yielded = true
	s.Screens[1].Yielded = false
	items, _ = BuildMenu(s)
	mon = items[3].Sub
	if mon[0].Label != `Reclaim Left · PDA S27A1-B27C2 (27", DISPLAY9)` || !mon[0].Checked || mon[0].Cmd != (Cmd{Kind: CmdReclaim, Monitor: "portrait"}) ||
		mon[1].Cmd != (Cmd{Kind: CmdYield, Monitor: "primary"}) || mon[1].Checked {
		t.Errorf("monitor submenu after yielding / opening %+v", mon)
	}
	items, cmds = BuildMenu(demoSnap())
	// IDs are unique and match the command table
	var walk func([]MenuItem)
	n := 0
	walk = func(ms []MenuItem) {
		for _, it := range ms {
			if it.ID != 0 {
				n++
				if cmds[it.ID] != it.Cmd {
					t.Errorf("command of ID %d differs", it.ID)
				}
			}
			walk(it.Sub)
		}
	}
	walk(items)
	if n != len(cmds) {
		t.Errorf("%d menu items, %d commands", n, len(cmds))
	}
	// Empty snapshot
	items, _ = BuildMenu(Snapshot{})
	if items[0].Label != "(no instances)" || !items[0].Disabled || items[2].Sub[0].Label != "(no monitors)" {
		t.Errorf("empty menu %+v", items[:3])
	}
	if InstLabel(InstView{Port: 9537}) != "Slot ? 9537" {
		t.Error("InstLabel without slot and owner")
	}
}

func TestPlacePopup(t *testing.T) {
	mon := geom.Rect{X: 0, Y: 0, W: 2560, H: 1440}
	icon := geom.Rect{X: 2272, Y: 1392, W: 32, H: 48}
	// Taskbar at the bottom: the panel is above the icon, clear of the taskbar and within the right edge
	r := PlacePopup(icon, geom.Rect{X: 0, Y: 0, W: 2560, H: 1392}, mon, 400, 600, 12)
	if r.Bottom() != 1392-12 || r.Right() > 2560-12 || r.X != 2272+16-200 {
		t.Errorf("taskbar at the bottom %+v", r)
	}
	// Icon at the right edge: clamped to the work area
	r = PlacePopup(geom.Rect{X: 2540, Y: 1400, W: 20, H: 40}, geom.Rect{X: 0, Y: 0, W: 2560, H: 1392}, mon, 400, 600, 12)
	if r.Right() != 2560-12 {
		t.Errorf("right edge %+v", r)
	}
	// Taskbar at the top
	r = PlacePopup(geom.Rect{X: 1000, Y: 0, W: 32, H: 48}, geom.Rect{X: 0, Y: 48, W: 2560, H: 1392}, mon, 400, 600, 12)
	if r.Y != 48+12 {
		t.Errorf("taskbar at the top %+v", r)
	}
	// Taskbar on the left
	r = PlacePopup(geom.Rect{X: 0, Y: 1300, W: 48, H: 32}, geom.Rect{X: 48, Y: 0, W: 2512, H: 1440}, mon, 400, 600, 12)
	if r.X != 48+12 || r.Bottom() > 1440-12 {
		t.Errorf("taskbar on the left %+v", r)
	}
	// Auto-hidden (work area equals the bounds): uses the screen edge closest to the icon, here the bottom
	r = PlacePopup(geom.Rect{X: 1200, Y: 1430, W: 20, H: 10}, mon, mon, 400, 600, 12)
	if r.Bottom() > 1430 {
		t.Errorf("auto-hidden taskbar %+v", r)
	}
	// Secondary monitor with negative coordinates
	neg := geom.Rect{X: -1440, Y: -402, W: 1440, H: 2560}
	r = PlacePopup(geom.Rect{X: -100, Y: 2110, W: 32, H: 48}, geom.Rect{X: -1440, Y: -402, W: 1440, H: 2512}, neg, 400, 600, 12)
	if r.Right() > -12 || r.Bottom() != 2110-12 {
		t.Errorf("secondary monitor with negative coordinates %+v", r)
	}
}

func TestICO(t *testing.T) {
	b, err := os.ReadFile("../../assets/tray.ico")
	if err != nil {
		t.Skip("no tray.ico: ", err)
	}
	es, err := ParseICO(b)
	if err != nil || len(es) == 0 {
		t.Fatalf("ParseICO: %v", err)
	}
	sizes := map[int]int{}
	for i, e := range es {
		sizes[e.W] = i
	}
	for want, got := range map[int]int{16: 16, 20: 24, 24: 24, 30: 32, 40: 48, 300: 256} {
		if w := es[PickEntry(es, want)].W; w != got {
			t.Errorf("PickEntry(%d) = %d; want %d", want, w, got)
		}
	}
	pix, err := IconImage(b, 30)
	if err != nil || len(pix) != 30*30*4 {
		t.Fatalf("IconImage: %v %d", err, len(pix))
	}
	opaque := 0
	for i := 0; i < len(pix); i += 4 {
		if pix[i] > pix[i+3] || pix[i+1] > pix[i+3] || pix[i+2] > pix[i+3] {
			t.Fatal("icon pixels are not premultiplied")
		}
		if pix[i+3] == 255 {
			opaque++
		}
	}
	if opaque == 0 {
		t.Error("the icon is fully transparent")
	}
	if _, err := ParseICO([]byte("not an icon")); err == nil {
		t.Error("non-.ico data should be rejected")
	}
}

func TestCanvas(t *testing.T) {
	c := NewCanvas(20, 20)
	c.Clear(RGBA{0, 0, 0, 0})
	c.FillRRect(FRect{2, 2, 16, 16}, 4, rgb(255, 0, 0))
	if _, _, r, a := c.At(10, 10); r != 255 || a != 255 {
		t.Errorf("the inside should be opaque red: r=%d a=%d", r, a)
	}
	if _, _, _, a := c.At(0, 0); a != 0 {
		t.Error("the outside should be transparent")
	}
	if _, _, _, a := c.At(3, 3); a == 0 || a == 255 {
		t.Errorf("the corner should be partly covered, a=%d", a)
	}
	// Stroke: the center stays empty
	c2 := NewCanvas(20, 20)
	c2.StrokeRRect(FRect{2, 2, 16, 16}, 3, 1, rgb(0, 0, 255))
	if _, _, _, a := c2.At(10, 10); a != 0 {
		t.Error("the inside of a stroke should be transparent")
	}
	if b, _, _, a := c2.At(10, 2); b != 255 || a != 255 {
		t.Error("the stroke should be opaque blue")
	}
	// Compositing a text mask: white text on black, half coverage
	c3 := NewCanvas(2, 1)
	c3.Clear(RGBA{0, 0, 0, 0})
	mask := []uint8{128, 128, 128, 0, 0, 0, 0, 0}
	c3.BlendMask(mask, 0, 0, 2, 1, rgb(255, 255, 255), false)
	if b, _, _, a := c3.At(0, 0); a != 128 || b != 128 {
		t.Errorf("half coverage: b=%d a=%d", b, a)
	}
	if _, _, _, a := c3.At(1, 0); a != 0 {
		t.Error("pixels without coverage should not change")
	}
	// Inverted mask (black text on white)
	c4 := NewCanvas(1, 1)
	c4.Clear(rgb(255, 255, 255))
	c4.BlendMask([]uint8{0, 0, 0, 255}, 0, 0, 1, 1, rgb(0, 0, 0), true)
	if b, g, r, a := c4.At(0, 0); b != 0 || g != 0 || r != 0 || a != 255 {
		t.Error("full coverage of an inverted mask should be black")
	}
}

func TestLayoutTitle(t *testing.T) {
	s := demoSnap()
	s.Title = "wingrid development instance"
	txt := "|" + strings.Join(opsText(BuildLayout(s, PaletteFor(true, true), 1, fakeMeasure{1})), "|") + "|"
	if !strings.Contains(txt, "|wingrid development instance|") || strings.Contains(txt, "|wingrid|") {
		t.Errorf("the title should be Snapshot.Title: %s", txt)
	}
}

func TestWrapText(t *testing.T) {
	m := fakeMeasure{1} // FontTiny: 5.5 per Western character, 11 per Chinese one
	cases := []struct {
		s    string
		w    int
		want []string
	}{
		{"中屏 · AOC M27Q100 · 120Hz", 200, []string{"中屏 · AOC M27Q100 · 120Hz"}},
		{"中屏 · AOC M27Q100 · 120Hz", 100, []string{"中屏 · AOC M27Q100", "120Hz"}},
		{"中屏 · AOC M27Q100 · 120Hz", 60, []string{"中屏", "AOC", "M27Q100", "120Hz"}},
		{"左屏 · PDA S27A1-B27C2 · 120Hz", 40, []string{"左屏", "PDA", "S27A1-B", "27C2", "120Hz"}},
		{"主屏 · 未开放", 40, []string{"主屏", "未开放"}},
		{"Center · AOC M27Q100 · 120Hz", 100, []string{"Center", "AOC M27Q100", "120Hz"}},
		{"Primary · not open", 50, []string{"Primary", "not open"}},
		{"", 40, nil},
		{"x", 0, nil},
	}
	for _, c := range cases {
		got := WrapText(m, FontTiny, c.s, c.w)
		if strings.Join(got, "|") != strings.Join(c.want, "|") {
			t.Errorf("WrapText(%q, %d) = %q; want %q", c.s, c.w, got, c.want)
		}
		for _, l := range got {
			if m.TextWidth(FontTiny, l) > c.w {
				t.Errorf("%q is too wide", l)
			}
		}
	}
}

// The diagram draws all monitors in their actual left-to-right order; a primary monitor that is not open and yielded monitors become
// labeled gray placeholders; labels are shown in full (wrapped, not truncated).
func TestGridScreens(t *testing.T) {
	for _, scale := range []float64{1, 1.5} {
		s := demoSnap()
		m := fakeMeasure{scale}
		lay := BuildLayout(s, PaletteFor(false, false), scale, m)
		card := lay.Sections[0].R
		var grid []Op
		for _, op := range lay.Ops {
			if op.R.Y >= card.Y && op.R.Bottom() <= card.Bottom() {
				grid = append(grid, op)
			}
		}
		xOf := func(text string) float64 { // center of the first text starting with text
			for _, op := range grid {
				if op.Kind == OpText && strings.HasPrefix(op.Text, text) {
					return op.R.X + op.R.W/2
				}
			}
			t.Fatalf("scale %v: no text %q", scale, text)
			return 0
		}
		// First label lines: Left, Center, Right from left to right; the placeholder text is inside the primary block in the middle
		l, c, r := xOf("Left"), xOf("Primary"), xOf("Right")
		if !(l < c && c < r) {
			t.Errorf("scale %v: monitors should be ordered from left to right: %v %v %v", scale, l, c, r)
		}
		for _, op := range grid {
			if op.Kind == OpText && strings.Contains(op.Text, "…") {
				t.Errorf("scale %v: label truncated: %q", scale, op.Text)
			}
			if op.Kind == OpText && m.TextWidth(op.Font, op.Text) > int(op.R.W) {
				t.Errorf("scale %v: %q is too wide", scale, op.Text)
			}
		}
		xOf("Primary · not open")
		xOf("120Hz")
		// Placeholder: filled gray, in the same area as the slot squares
		found := false
		for _, op := range grid {
			if op.Kind == OpFill && op.Color == PaletteFor(false, false).KindColor(KindYielded) && op.R.X < r && op.R.Right() > l {
				found = true
			}
		}
		if !found {
			t.Errorf("scale %v: a primary monitor that is not open should be a gray placeholder", scale)
		}
	}
	// Yielded monitor: one placeholder, no slots drawn; besides "Yielded", the legend lists no state that was not drawn
	s := demoSnap()
	s.Screens[2].Yielded = true
	for i := 3; i < 7; i++ {
		s.Slots[i].Kind = KindYielded
	}
	lay := BuildLayout(s, PaletteFor(false, false), 1, fakeMeasure{1})
	txt := "|" + strings.Join(opsText(lay), "|") + "|"
	if !strings.Contains(txt, "|Yielded|") || strings.Contains(txt, "|Error|") || strings.Contains(txt, "|Held|") {
		t.Errorf("a yielded monitor should be a placeholder and the legend should not list its slot states: %s", txt)
	}
	for i := 3; i < 7; i++ {
		if lay.Slots[i] != (FRect{}) {
			t.Errorf("slot %d on a yielded monitor should have no square: %v", i+1, lay.Slots[i])
		}
	}
	// The slots of a development instance are off screen: the monitor uses their bounding rectangle and the squares stay inside the card
	s = demoSnap()
	for i := 0; i < 3; i++ {
		s.Slots[i].Rect.X -= 40000
	}
	lay = BuildLayout(s, PaletteFor(false, false), 1, fakeMeasure{1})
	card := lay.Sections[0].R
	for i, r := range lay.Slots {
		if r.W <= 0 || r.X < card.X || r.Right() > card.Right() || r.Y < card.Y || r.Bottom() > card.Bottom() {
			t.Errorf("square of off-screen slot %d %v is not inside the card %v", i+1, r, card)
		}
	}
}

// If all monitors have a physical size they are drawn by it: the placeholder of a 27-inch primary monitor is as large as a 27-inch
// portrait one (with width and height swapped), a 16-inch laptop screen is clearly smaller than the primary, and its slots are still
// wide enough for the slot number. If one monitor has no size, all fall back to pixels (the primary is as wide as the laptop screen,
// both 2560). The position, model and refresh rate of each label take a line each (never squeezed into one line because the label of
// some monitor is short).
func TestGridPhysicalProportion(t *testing.T) {
	r := func(x, y, w, h int) geom.Rect { return geom.Rect{X: x, Y: y, W: w, H: h} }
	snap := func(sized bool) Snapshot {
		s := Snapshot{
			Slots: []SlotView{
				{No: 1, Monitor: "D1", Rect: r(2560, 0, 637, 1552), Kind: KindFree},
				{No: 2, Monitor: "D1", Rect: r(3201, 0, 637, 1552), Kind: KindFree},
				{No: 3, Monitor: "D1", Rect: r(3842, 0, 637, 1552), Kind: KindFree},
				{No: 4, Monitor: "D1", Rect: r(4483, 0, 637, 1552), Kind: KindFree},
				{No: 5, Monitor: "D9", Rect: r(-1440, -402, 718, 1254), Kind: KindFree},
				{No: 6, Monitor: "D9", Rect: r(-718, -402, 718, 1254), Kind: KindFree},
				{No: 7, Monitor: "D9", Rect: r(-1440, 856, 718, 1254), Kind: KindFree},
				{No: 8, Monitor: "D9", Rect: r(-718, 856, 718, 1254), Kind: KindFree},
				{No: 9, Monitor: "D5", Rect: r(0, 0, 637, 1392), Kind: KindYielded},
			},
			Screens: []ScreenView{
				{Device: "D9", Rect: r(-1440, -402, 1440, 2512), Bounds: r(-1440, -402, 1440, 2560), Caption: "Left · PDA S27A1-B27C2 · 120Hz", SizeInch: 27},
				{Device: "D5", Rect: r(0, 0, 2560, 1392), Bounds: r(0, 0, 2560, 1440), Caption: "Center · AOC M27Q100 · 120Hz", Primary: true, Yielded: true, SizeInch: 27},
				{Device: "D1", Rect: r(2560, 0, 2560, 1552), Bounds: r(2560, 0, 2560, 1600), Caption: "Right · AUO · 240Hz", SizeInch: 16},
			},
		}
		if !sized {
			s.Screens[2].SizeInch = 0
		}
		return s
	}
	holder := func(lay Layout) FRect { // placeholder of the primary monitor: the widest gray fill
		var best FRect
		for _, op := range lay.Ops {
			if op.Kind == OpFill && op.Color == PaletteFor(false, false).KindColor(KindYielded) && op.R.W > best.W {
				best = op.R
			}
		}
		return best
	}
	span := func(rs []FRect) (w, h float64) {
		x0, y0, x1, y1 := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
		for _, r := range rs {
			x0, y0, x1, y1 = math.Min(x0, r.X), math.Min(y0, r.Y), math.Max(x1, r.Right()), math.Max(y1, r.Bottom())
		}
		return x1 - x0, y1 - y0
	}
	for _, scale := range []float64{1, 1.5} {
		m := fakeMeasure{scale}
		lay := BuildLayout(snap(true), PaletteFor(false, false), scale, m)
		h := holder(lay)
		lw, lh := span(lay.Slots[4:8])
		rw, _ := span(lay.Slots[0:4])
		if math.Abs(h.W-lh) > 3*scale || math.Abs(h.H-lw) > 4*scale {
			t.Errorf("scale %v: the placeholder of the 27-inch primary monitor %vx%v should be as large as the 27-inch portrait one %vx%v with width and height swapped", scale, h.W, h.H, lw, lh)
		}
		if !(rw < h.W*0.7) {
			t.Errorf("scale %v: the width of the 16-inch laptop screen %v should be clearly smaller than the 27-inch primary %v", scale, rw, h.W)
		}
		if h.H < 40*scale {
			t.Errorf("scale %v: placeholder of the primary monitor too small: %v", scale, h)
		}
		for i := 0; i < 4; i++ {
			if lay.Slots[i].W < 14*scale {
				t.Errorf("scale %v: slot %d of the laptop screen is too narrow for its number: %v", scale, i+1, lay.Slots[i])
			}
		}
		txt := "|" + strings.Join(opsText(lay), "|") + "|"
		for _, want := range []string{"|1|", "|4|", "|Right|AUO|240Hz|", "|Center|AOC M27Q100|120Hz|", "|Left|"} {
			if !strings.Contains(txt, want) {
				t.Errorf("scale %v: missing %q: %s", scale, want, txt)
			}
		}
	}
	// One monitor has no physical size: by pixels, the laptop screen (2560 wide) is as wide as the primary
	lay := BuildLayout(snap(false), PaletteFor(false, false), 1, fakeMeasure{1})
	rw, _ := span(lay.Slots[0:4])
	if h := holder(lay); math.Abs(rw-h.W) > 4 {
		t.Errorf("by pixels, the width of the laptop screen %v should equal the primary %v", rw, h.W)
	}
}

// Instances that could not be moved off a yielded monitor and wait in place: the slots are still drawn and show the instance, with
// "Yielded" below the label; without instances the whole monitor stays a placeholder.
func TestGridYieldedScreenShowsWaitingInstances(t *testing.T) {
	r := func(x, y, w, h int) geom.Rect { return geom.Rect{X: x, Y: y, W: w, H: h} }
	snap := func(kind5 string) Snapshot {
		return Snapshot{
			Slots: []SlotView{
				{No: 1, Monitor: "D1", Rect: r(2560, 0, 1280, 1552), Kind: KindInstance},
				{No: 2, Monitor: "D1", Rect: r(3840, 0, 1280, 1552), Kind: KindInstance},
				{No: 5, Monitor: "D9", Rect: r(-1440, -402, 718, 1254), Kind: kind5},
				{No: 6, Monitor: "D9", Rect: r(-718, -402, 718, 1254), Kind: KindYielded},
				{No: 7, Monitor: "D9", Rect: r(-1440, 856, 718, 1254), Kind: KindYielded},
				{No: 8, Monitor: "D9", Rect: r(-718, 856, 718, 1254), Kind: KindYielded},
			},
			Screens: []ScreenView{
				{Device: "D9", Rect: r(-1440, -402, 1440, 2512), Bounds: r(-1440, -402, 1440, 2560), Caption: "Left · PDA · 120Hz", Yielded: true},
				{Device: "D1", Rect: r(2560, 0, 2560, 1552), Bounds: r(2560, 0, 2560, 1600), Caption: "Right · AUO · 240Hz"},
			},
		}
	}
	for _, kind := range []string{KindInstance, KindHold, KindBad} {
		lay := BuildLayout(snap(kind), PaletteFor(false, false), 1, fakeMeasure{1})
		if lay.Slots[2].W == 0 {
			t.Fatalf("%s: slot 5 of the instance waiting on the yielded monitor should be drawn", kind)
		}
		txt := "|" + strings.Join(opsText(lay), "|") + "|"
		for _, want := range []string{"|5|", "|6|", "Yielded"} {
			if !strings.Contains(txt, want) {
				t.Errorf("%s: missing %q: %s", kind, want, txt)
			}
		}
		found := false
		for _, op := range lay.Ops {
			if op.Kind == OpFill && op.R == lay.Slots[2] && op.Color == PaletteFor(false, false).KindColor(kind) {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: slot 5 should be colored by the instance state", kind)
		}
	}
	lay := BuildLayout(snap(KindYielded), PaletteFor(false, false), 1, fakeMeasure{1})
	for i := 2; i < 6; i++ {
		if lay.Slots[i] != (FRect{}) {
			t.Errorf("a yielded monitor without instances should be a placeholder without slots: slot %d %v", i, lay.Slots[i])
		}
	}
	if txt := strings.Join(opsText(lay), "|"); !strings.Contains(txt, "Yielded") {
		t.Errorf("missing placeholder text: %s", txt)
	}
}

func TestBuildNotice(t *testing.T) {
	p := PaletteFor(false, true)
	short := BuildNotice("Title", "One line", p, 1, fakeMeasure{1})
	long := BuildNotice("A title that is much too long for one line of the notice", strings.Repeat("words and more ", 60), p, 1, fakeMeasure{1})
	if short.W != noticeW || long.W != noticeW || short.H >= long.H {
		t.Errorf("sizes: %dx%d, %dx%d", short.W, short.H, long.W, long.H)
	}
	if n := len(short.Ops); n != 3 { // icon, title, text
		t.Errorf("%d operations", n)
	}
	if n := len(long.Ops); n != 2+noticeLines || !strings.HasSuffix(long.Ops[n-1].Text, "…") {
		t.Errorf("a long text must be cut: %d operations", n)
	}
	for _, o := range long.Ops {
		if o.R.X < 0 || o.R.Y < 0 || o.R.Right() > float64(long.W) || o.R.Bottom() > float64(long.H) {
			t.Errorf("outside the notice: %+v", o)
		}
		if o.Kind == OpText && (fakeMeasure{1}).TextWidth(o.Font, o.Text) > int(o.R.W) {
			t.Errorf("too wide: %q", o.Text)
		}
	}
}

func TestWrapSentence(t *testing.T) {
	m := fakeMeasure{1} // FontSmall: 6 per Western character, 12 per Chinese one
	cases := []struct {
		s    string
		w    int
		want string
	}{
		{"No instance is idle", 72, "No instance|is idle"},
		{"空闲、启动超过 2 小时的实例都没有。", 108, "空闲、启动超过 2|小时的实例都没有。"},
		{"启动超过两小时，都没有", 84, "启动超过两小|时，都没有"},
		{"averyveryverylongword x", 60, "averyveryv|erylongwor|d x"},
		{"", 60, ""},
	}
	for _, c := range cases {
		if got := strings.Join(wrapSentence(m, FontSmall, c.s, c.w), "|"); got != c.want {
			t.Errorf("%q, %d: %q; want %q", c.s, c.w, got, c.want)
		}
	}
}
