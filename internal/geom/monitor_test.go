package geom

import (
	"reflect"
	"strings"
	"testing"
)

// The three monitors of the test machine (2026-10-02): left DISPLAY9 = PDA S27A1-B27C2 (27", portrait), center DISPLAY5 = AOC M27Q100 (27", primary), right DISPLAY1 = AUO built-in laptop panel.
func namedMachine() []Monitor {
	mons := machine()
	mons[0].Vendor, mons[0].Name, mons[0].SizeInch = "AOC", "M27Q100", 27.0
	mons[1].Vendor, mons[1].Name, mons[1].SizeInch = "PDA", "S27A1-B27C2", 27.2
	mons[2].Vendor, mons[2].SizeInch, mons[2].Builtin = "AUO", 15.56, true
	Annotate(mons)
	return mons
}

func TestAnnotatePositions(t *testing.T) {
	mons := namedMachine()
	got := map[string]string{}
	for _, m := range mons {
		got[m.Device] = m.Position
	}
	if want := map[string]string{"DISPLAY9": "Left", "DISPLAY5": "Center", "DISPLAY1": "Right"}; !reflect.DeepEqual(got, want) {
		t.Errorf("positions %v, want %v", got, want)
	}
	want := map[string]string{
		"DISPLAY5": "Center · AOC M27Q100 (27\", primary, DISPLAY5)",
		"DISPLAY9": "Left · PDA S27A1-B27C2 (27.2\", DISPLAY9)",
		"DISPLAY1": "Right · AUO (15.6\", built-in, DISPLAY1)",
	}
	for _, m := range mons {
		if m.Label != want[m.Device] || m.DisplayName() != want[m.Device] {
			t.Errorf("name of %s is %q, want %q", m.Device, m.Label, want[m.Device])
		}
	}
	if r := mons[2].Ref(); r != "Right (DISPLAY1)" {
		t.Errorf("short reference %q", r)
	}

	// Two side by side: left and right
	two := []Monitor{{Device: "B", Bounds: Rect{10, 0, 10, 10}}, {Device: "A", Bounds: Rect{0, 0, 10, 10}}}
	Annotate(two)
	if two[1].Position != "Left" || two[0].Position != "Right" {
		t.Errorf("two monitors: %+v", two)
	}
	// More than three: Screen 1, Screen 2 and so on from left to right
	four := []Monitor{{Device: "D", Bounds: Rect{X: 300}}, {Device: "A", Bounds: Rect{X: -100}}, {Device: "C", Bounds: Rect{X: 200}}, {Device: "B", Bounds: Rect{X: 0}}}
	Annotate(four)
	var pos []string
	for _, m := range four {
		pos = append(pos, m.Device+"="+m.Position)
	}
	if want := []string{"D=Screen 4", "A=Screen 1", "C=Screen 3", "B=Screen 2"}; !reflect.DeepEqual(pos, want) {
		t.Errorf("four monitors %v, want %v", pos, want)
	}
	one := []Monitor{{Device: "X"}}
	Annotate(one)
	if one[0].Position != "Screen 1" || one[0].Label != "Screen 1 (X)" {
		t.Errorf("one monitor: %+v", one[0])
	}
	// Without EDID information and position name only the device name is given
	if n := (Monitor{Device: "DISPLAY3"}).DisplayName(); n != "DISPLAY3" {
		t.Errorf("bare device name %q", n)
	}
	if md := (Monitor{Vendor: "AOC", Name: "AOC 27G2"}).Model(); md != "AOC 27G2" {
		t.Errorf("the model should not repeat the vendor: %q", md)
	}
}

func TestResolveMonitor(t *testing.T) {
	mons := namedMachine()
	cases := map[string]string{
		"DISPLAY1": "DISPLAY1", "display9": "DISPLAY9", `\\.\DISPLAY5`: "DISPLAY5",
		"left": "DISPLAY9", "Center": "DISPLAY5", " right ": "DISPLAY1", "primary": "DISPLAY5", "screen 2": "DISPLAY5",
		"左屏": "DISPLAY9", "中屏": "DISPLAY5", " 右屏 ": "DISPLAY1", "主屏": "DISPLAY5",
		"M27Q100": "DISPLAY5", "aoc m27q100": "DISPLAY5", "AUO": "DISPLAY1", "S27A1-B27C2": "DISPLAY9", "pda": "DISPLAY9",
		"b27c2": "DISPLAY9", // matches a part of the model
	}
	for q, want := range cases {
		m, err := ResolveMonitor(mons, q)
		if err != nil || m.Device != want {
			t.Errorf("%q → %s %v, want %s", q, m.Device, err, want)
		}
	}
	// With more than three monitors the position names are "Screen N"; the space is optional
	four := append(namedMachine(), Monitor{Device: "DISPLAY7", Bounds: Rect{X: 9000}})
	Annotate(four)
	for _, q := range []string{"Screen 4", "screen4", "屏4"} {
		if m, err := ResolveMonitor(four, q); err != nil || m.Device != "DISPLAY7" {
			t.Errorf("%s → %s %v", q, m.Device, err)
		}
	}
	// Unknown or ambiguous: an error that lists the monitors present
	if _, err := ResolveMonitor(mons, "DISPLAY7"); err == nil || !strings.Contains(err.Error(), "no such monitor") || !strings.Contains(err.Error(), "Center · AOC M27Q100") {
		t.Errorf("an unknown monitor should be an error with a list: %v", err)
	}
	if _, err := ResolveMonitor(mons, "27"); err == nil || !strings.Contains(err.Error(), "several") {
		t.Errorf("27 is part of two models and should be ambiguous: %v", err)
	}
	if _, err := ResolveMonitor(mons, " "); err == nil {
		t.Error("an empty name should be an error")
	}
	// With two monitors there is no center one
	two := namedMachine()[1:]
	Annotate(two)
	for _, q := range []string{"center", "中屏"} {
		if _, err := ResolveMonitor(two, q); err == nil {
			t.Errorf("%s should not match with two monitors", q)
		}
	}
}

func TestParseEDID(t *testing.T) {
	b := make([]byte, 128)
	copy(b, "\x00\xff\xff\xff\xff\xff\xff\x00")
	// AOC: A=1 O=15 C=3 → 0b0_00001_01111_00011 = 0x05E3
	b[8], b[9] = 0x05, 0xE3
	b[21], b[22] = 60, 34 // cm
	// First detailed timing descriptor: nonzero pixel clock, 597 mm wide, 336 mm high (0x255 / 0x150)
	b[54], b[55] = 0x01, 0x02
	b[54+12], b[54+13], b[54+14] = 0x55, 0x50, 0x21
	v, w, h, ok := ParseEDID(b)
	if !ok || v != "AOC" || w != 597 || h != 336 {
		t.Fatalf("parsed %q %d×%d %v", v, w, h, ok)
	}
	if in := InchText(DiagonalInch(w, h)); in != "27" {
		t.Errorf("597×336 mm should be about 27 inches: %s", in)
	}
	// Without a detailed timing descriptor the cm values are used
	b[54], b[55] = 0, 0
	if _, w, h, _ := ParseEDID(b); w != 600 || h != 340 {
		t.Errorf("fallback to cm: %d×%d", w, h)
	}
	if _, _, _, ok := ParseEDID(b[:100]); ok {
		t.Error("too short a block should fail")
	}
	if VendorFromEDID(0x06, 0xAF) != "AUO" || VendorFromEDID(0, 0) != "" {
		t.Errorf("vendor code: %q", VendorFromEDID(0x06, 0xAF))
	}
	if DiagonalInch(0, 10) != 0 || InchText(0) != "" || InchText(15.56) != "15.6" {
		t.Error("an unknown size should be empty")
	}
	// A detailed timing with size 0 also falls back to cm; a nonzero size is used without comparing it with the cm values
	b[54], b[55] = 0x01, 0x02
	b[54+12], b[54+13], b[54+14] = 0, 0, 0
	if _, w, h, _ := ParseEDID(b); w != 600 || h != 340 {
		t.Errorf("fallback to cm when the detailed timing size is 0: %d×%d", w, h)
	}
	b[54+12], b[54+13], b[54+14] = 0x58, 0xD7, 0x10 // 344×215 mm (laptop panel of the test machine); the cm values are still 60×34
	if _, w, h, _ := ParseEDID(b); w != 344 || h != 215 {
		t.Errorf("the detailed timing should give mm: %d×%d", w, h)
	}
	// Inches as nominal sizes: rounded to 0.01 first, then to 0.1 (15.548 → 15.6), no decimals for whole numbers
	for _, c := range []struct {
		w, h int
		want string
	}{
		{344, 194, "15.6"}, {597, 336, "27"}, {344, 215, "16"}, {527, 296, "23.8"}, {294, 165, "13.3"}, {698, 393, "31.5"}, {382, 215, "17.3"},
	} {
		if got := InchText(DiagonalInch(c.w, c.h)); got != c.want {
			t.Errorf("%d×%d mm: %s inches, want %s", c.w, c.h, got, c.want)
		}
	}
	if InchText(15.55) != "15.6" || InchText(15.548) != "15.6" || InchText(15.544) != "15.5" || InchText(26.955) != "27" {
		t.Errorf("nominal rounding: %s %s %s %s", InchText(15.55), InchText(15.548), InchText(15.544), InchText(26.955))
	}
	if k := EDIDRegKey(`\\?\DISPLAY#AOC2702#5&1a2b3c&0&UID4353#{e6f07b5f-ee97-4a90-b076-33f57bf4eaa7}`); k != `SYSTEM\CurrentControlSet\Enum\DISPLAY\AOC2702\5&1a2b3c&0&UID4353\Device Parameters` {
		t.Errorf("registry key %q", k)
	}
	if EDIDRegKey(`\\?\USB#x`) != "" || EDIDRegKey("") != "" {
		t.Error("a wrong format should return an empty string")
	}
	if !IsBuiltinOutput("internal") || !IsBuiltinOutput("edp") || IsBuiltinOutput("hdmi") {
		t.Error("built-in panel detection")
	}
}

func TestMonitorInstanceID(t *testing.T) {
	if id := MonitorInstanceID(`\\?\DISPLAY#AOC2702#5&1a2b3c&0&UID4353#{e6f07b5f-ee97-4a90-b076-33f57bf4eaa7}`); id != `AOC2702\5&1a2b3c&0&UID4353` {
		t.Fatalf("device instance: %q", id)
	}
	if MonitorInstanceID(`\\?\USB#x`) != "" || MonitorInstanceID("") != "" || MonitorInstanceID(`\\?\DISPLAY##x#{}`) != "" {
		t.Fatal("a wrong format should be empty")
	}
	a := Monitor{Device: "DISPLAY5", ID: `AOC2702\5&1&0&UID1`}
	b := Monitor{Device: "DISPLAY5", ID: `DEL4321\5&9&0&UID7`}
	if a.PrimaryKey() == b.PrimaryKey() || a.PrimaryKey() != `DISPLAY5@AOC2702\5&1&0&UID1` {
		t.Fatalf("the primary monitor key should contain the identity: %q %q", a.PrimaryKey(), b.PrimaryKey())
	}
}

// The windows subcommand lists windows by this: the primary monitor has slots too (assignable after reclaim), so windows on it must be listed; windows off screen are not.
func TestOnAnyMonitor(t *testing.T) {
	mons := []Monitor{{Device: "DISPLAY5", Primary: true, Bounds: Rect{W: 2560, H: 1440}}, {Device: "DISPLAY1", Bounds: Rect{X: 2560, W: 2560, H: 1600}}}
	if !OnAnyMonitor(Rect{X: 100, Y: 100, W: 600, H: 1200}, mons) {
		t.Error("a window on the primary monitor should count as on screen")
	}
	if !OnAnyMonitor(Rect{X: 3000, W: 600, H: 1200}, mons) {
		t.Error("a window on a secondary monitor should count as on screen")
	}
	if OnAnyMonitor(Rect{X: 9000, W: 600, H: 1200}, mons) || OnAnyMonitor(Rect{X: 100, Y: 100, W: 600, H: 1200}, nil) {
		t.Error("off screen or without monitors it should not count")
	}
}

// Position names are Left / Center / Right or Top / Middle / Bottom only when the arrangement is purely side by side (no horizontal overlap) or purely stacked, otherwise "Screen N".
func TestAnnotateArrangement(t *testing.T) {
	pos := func(mons []Monitor) []string {
		Annotate(mons)
		var out []string
		for _, m := range mons {
			out = append(out, m.Device+"="+m.Position)
		}
		return out
	}
	// Stacked: not called left and right
	if got, want := pos([]Monitor{{Device: "B", Bounds: Rect{0, 1440, 2560, 1440}}, {Device: "A", Bounds: Rect{0, 0, 2560, 1440}}}), []string{"B=Bottom", "A=Top"}; !reflect.DeepEqual(got, want) {
		t.Errorf("two stacked %v, want %v", got, want)
	}
	if got, want := pos([]Monitor{{Device: "A", Bounds: Rect{100, -1080, 1920, 1080}}, {Device: "B", Bounds: Rect{0, 0, 2560, 1440}}, {Device: "C", Bounds: Rect{300, 1440, 1920, 1080}}}), []string{"A=Top", "B=Middle", "C=Bottom"}; !reflect.DeepEqual(got, want) {
		t.Errorf("three stacked %v, want %v", got, want)
	}
	// Neither purely side by side nor purely stacked (L shape): Screen N from left to right
	if got, want := pos([]Monitor{{Device: "A", Bounds: Rect{0, 0, 2560, 1440}}, {Device: "B", Bounds: Rect{2560, 0, 1920, 1080}}, {Device: "C", Bounds: Rect{0, 1440, 1920, 1080}}}), []string{"A=Screen 1", "B=Screen 3", "C=Screen 2"}; !reflect.DeepEqual(got, want) {
		t.Errorf("three in an L shape %v, want %v", got, want)
	}
	// Side by side and touching (including a portrait monitor at a different height): Left / Center / Right
	if got, want := pos(machine()), []string{"DISPLAY5=Center", "DISPLAY9=Left", "DISPLAY1=Right"}; !reflect.DeepEqual(got, want) {
		t.Errorf("test machine %v, want %v", got, want)
	}
}

// "Screen N" (numbered from left to right) finds a monitor whatever the number of monitors, in both languages.
func TestResolveMonitorOrdinal(t *testing.T) {
	mons := namedMachine()
	for q, want := range map[string]string{"screen 1": "DISPLAY9", "screen 2": "DISPLAY5", "Screen3": "DISPLAY1", "屏 1": "DISPLAY9", "屏2": "DISPLAY5", "屏 3": "DISPLAY1"} {
		if m, err := ResolveMonitor(mons, q); err != nil || m.Device != want {
			t.Errorf("%q → %s %v, want %s", q, m.Device, err, want)
		}
	}
	for _, q := range []string{"screen 4", "屏 4"} {
		if _, err := ResolveMonitor(mons, q); err == nil {
			t.Errorf("%s should not exist with three monitors", q)
		}
	}
}
