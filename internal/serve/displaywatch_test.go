package serve

import (
	"fmt"
	"strings"
	"testing"

	"github.com/bugstan/wingrid/internal/geom"
)

func watchMons(rightHz float64, rightDPI int) []geom.Monitor {
	return []geom.Monitor{
		{Device: "DISPLAY5", Primary: true, Bounds: geom.Rect{W: 2560, H: 1440}, DPI: 96, Scale: 1, RefreshHz: 120},
		{Device: "DISPLAY1", Bounds: geom.Rect{X: 2560, W: 2560, H: 1600}, DPI: rightDPI, Scale: float64(rightDPI) / 96, RefreshHz: rightHz, Adapter: "Intel(R) Graphics", Output: "internal"},
		{Device: "DISPLAY9", Bounds: geom.Rect{X: -1440, W: 1440, H: 2560}, DPI: 96, Scale: 1, RefreshHz: 120, Adapter: "DisplayLink USB Device", Output: "displayport"},
	}
}

func TestDisplayWatchDebounce(t *testing.T) {
	var w displayWatch
	if _, _, ok := w.observe(watchMons(60, 144), 0); ok {
		t.Fatal("the first sample only sets the baseline")
	}
	if _, _, ok := w.observe(watchMons(60, 144), 3000); ok {
		t.Fatal("nothing changed")
	}
	// The refresh rate changes to 240: the first sighting only makes it pending, a second one within 2 seconds has no effect, a later one takes effect with the time of the first sighting
	if _, _, ok := w.observe(watchMons(240, 144), 6000); ok {
		t.Fatal("the first sighting must not take effect")
	}
	if _, _, ok := w.observe(watchMons(240, 144), 7000); ok {
		t.Fatal("less than 2 seconds must not take effect")
	}
	ch, at, ok := w.observe(watchMons(240, 144), 9000)
	if !ok || at != 6000 || len(ch) != 1 || ch[0].Device != "DISPLAY1" || !strings.Contains(ch[0].Text, "refresh rate 60 → 240 Hz") {
		t.Fatalf("should take effect: %v %d %+v", ok, at, ch)
	}
	// Intermediate states while settings are being adjusted (such as changing the scale and back): two different samples restart the timer, and returning to the previous settings cancels it
	w.observe(watchMons(240, 96), 12000)
	if _, _, ok := w.observe(watchMons(240, 144), 15000); ok {
		t.Fatal("returning to the settings in effect is not a change")
	}
	w.observe(watchMons(240, 96), 18000)
	ch, _, ok = w.observe(watchMons(240, 96), 21000)
	if !ok || !strings.Contains(ch[0].Text, "scale 150% → 100%") {
		t.Fatalf("scale change: %+v", ch)
	}
}

func TestDiffMonitorsTopology(t *testing.T) {
	old := watchMons(60, 144)
	cur := old[:2]
	ch := DiffMonitors(old, cur)
	if len(ch) != 1 || !ch[0].Topology || !strings.Contains(ch[0].Text, "DISPLAY9 disconnected") {
		t.Fatalf("%+v", ch)
	}
	if text, hit := affectedBy(ch, "DISPLAY1"); !hit || !strings.Contains(text, "disconnected") {
		t.Fatal("connecting / disconnecting affects all instances")
	}
	ch = DiffMonitors(cur, old)
	if len(ch) != 1 || !strings.Contains(ch[0].Text, "DISPLAY9 connected") {
		t.Fatalf("%+v", ch)
	}
	ch = DiffMonitors(watchMons(60, 144), watchMons(120, 144))
	if _, hit := affectedBy(ch, "DISPLAY9"); hit {
		t.Fatal("a refresh rate change on the right monitor does not affect instances on the left one")
	}
	if text, hit := affectedBy(ch, "DISPLAY1"); !hit || !strings.Contains(text, "60 → 120") {
		t.Fatal("instances on the right monitor are affected")
	}
}

// After a monitor change and a relayout (the layout in effect is the new one), instances that could not be moved and wait in place are still registered with slot numbers of the old layout.
// When the slot with that number in the new layout is on another monitor, it must not decide which monitor is affected, or the display event would be missed.
func TestDisplayAffectedEvacuating(t *testing.T) {
	ch := DiffMonitors(watchMons(60, 144), func() []geom.Monitor { m := watchMons(60, 144); m[2].RefreshHz = 60; return m }())
	if len(ch) != 1 || ch[0].Device != "DISPLAY9" {
		t.Fatalf("%+v", ch)
	}
	// New layout: slots 1 to 5 on the right monitor DISPLAY1, 6 to 8 on the left monitor DISPLAY9
	var slots []geom.Slot
	for no := 1; no <= 8; no++ {
		dev := "DISPLAY1"
		if no >= 6 {
			dev = "DISPLAY9"
		}
		slots = append(slots, geom.Slot{No: no, Device: dev})
	}
	insts := []displayInst{
		{Port: 9533, Slot: 1, WindowDev: "DISPLAY1"},
		{Port: 9534, Slot: 6, WindowDev: "DISPLAY9"},
		// Waiting to be moved: slot 5 of the old layout is on the left monitor, and the window is still there
		{Port: 9535, Slot: 5, Evacuating: true, WindowDev: "DISPLAY9"},
		// Waiting to be moved and the window's monitor is unknown: nothing to judge by, so it counts as affected
		{Port: 9536, Slot: 2, Evacuating: true},
	}
	got := map[int]string{}
	for _, h := range displayAffected(ch, slots, insts) {
		got[h.Port] = h.Text
	}
	if _, ok := got[9533]; ok {
		t.Error("an instance on the right monitor is not affected by a refresh rate change on the left one")
	}
	for _, p := range []int{9534, 9535, 9536} {
		if !strings.Contains(got[p], "DISPLAY9 refresh rate 120 → 60 Hz") {
			t.Errorf("port %d should get a display event: %q (all: %v)", p, got[p], got)
		}
	}
}

// planMons returns three monitors with work areas (so that geom.ComputeSlots can divide them into slots): landscape DISPLAY1 on the right, portrait DISPLAY9 on the left, primary DISPLAY5 (the taskbar takes 48 pixels).
func planMons() []geom.Monitor {
	return []geom.Monitor{
		{Device: "DISPLAY5", Primary: true, Bounds: geom.Rect{W: 2560, H: 1440}, Work: geom.Rect{W: 2560, H: 1392}, DPI: 96, Scale: 1, RefreshHz: 120},
		{Device: "DISPLAY1", Bounds: geom.Rect{X: 2560, W: 2560, H: 1600}, Work: geom.Rect{X: 2560, W: 2560, H: 1600}, DPI: 144, Scale: 1.5, RefreshHz: 60},
		{Device: "DISPLAY9", Bounds: geom.Rect{X: -1440, W: 1440, H: 2560}, Work: geom.Rect{X: -1440, W: 1440, H: 2560}, DPI: 96, Scale: 1, RefreshHz: 120},
	}
}

// Monitor changes are detected only by polling (syswatch no longer has a message channel for them). Every change that used to trigger a relayout through messages (WM_DISPLAYCHANGE resolution,
// WM_DPICHANGED scale, work area changes, connected / removed monitors) must change the monitor signature and be confirmed within 3 to 6 seconds by the sample taken every 3 seconds,
// and planDisplayChange must give the actions the message channel used to take: a relayout if the slots changed (relayout moves instances, updates the layout in effect and sends its own notification),
// plus display events and the "Monitor settings changed" notification (observeDisplays always wakes the allocation queue).
func TestDisplayChangeActions(t *testing.T) {
	base := planMons()
	baseSlots, _ := geom.ComputeSlots(base)
	first := func(dev string) int {
		for _, sl := range baseSlots {
			if sl.Device == dev {
				return sl.No
			}
		}
		t.Fatalf("%s has no slots", dev)
		return 0
	}
	insts := []displayInst{{Port: 9533, Slot: first("DISPLAY1")}, {Port: 9534, Slot: first("DISPLAY9")}, {Port: 9535, Slot: first("DISPLAY5")}}
	for _, c := range []struct {
		name     string
		change   func([]geom.Monitor) []geom.Monitor
		text     string
		relayout bool
		ports    []int
	}{
		{"resolution (WM_DISPLAYCHANGE)", func(m []geom.Monitor) []geom.Monitor {
			m[1].Bounds.W, m[1].Bounds.H, m[1].Work.W, m[1].Work.H = 1920, 1200, 1920, 1200
			return m
		}, "resolution 2560×1600 → 1920×1200", true, []int{9533}},
		{"work area (taskbar hidden)", func(m []geom.Monitor) []geom.Monitor { m[0].Work.H = 1440; return m }, "DISPLAY5 position or work area changed", true, []int{9535}},
		{"monitor removed", func(m []geom.Monitor) []geom.Monitor { return m[:2] }, "DISPLAY9 disconnected", true, []int{9533, 9534, 9535}},
		{"monitor connected", func(m []geom.Monitor) []geom.Monitor {
			return append(m, geom.Monitor{Device: "DISPLAY2", Bounds: geom.Rect{X: 5120, W: 2560, H: 1440}, Work: geom.Rect{X: 5120, W: 2560, H: 1440}, DPI: 96, Scale: 1, RefreshHz: 144})
		}, "DISPLAY2 connected", true, []int{9533, 9534, 9535}},
		// Scale and refresh rate do not change the slots (they are computed in physical pixels): no relayout, only events and a notification
		{"scale (WM_DPICHANGED)", func(m []geom.Monitor) []geom.Monitor { m[1].DPI, m[1].Scale = 96, 1; return m }, "scale 150% → 100%", false, []int{9533}},
		{"refresh rate", func(m []geom.Monitor) []geom.Monitor { m[2].RefreshHz = 60; return m }, "refresh rate 120 → 60 Hz", false, []int{9534}},
	} {
		t.Run(c.name, func(t *testing.T) {
			cur := c.change(planMons())
			curSlots, _ := geom.ComputeSlots(cur)
			// A sample every 3 seconds: the change happens between two samples, the next sample makes it pending, and the one after that (at least 2 seconds later) makes it take effect
			var w displayWatch
			w.observe(base, 0)
			if _, _, ok := w.observe(cur, 3000); ok {
				t.Fatal("the first sighting of the change should only be pending")
			}
			changes, at, ok := w.observe(cur, 6000)
			if !ok || at != 3000 || len(changes) == 0 {
				t.Fatalf("the second sample should take effect: %v %d %+v", ok, at, changes)
			}
			a := planDisplayChange(changes, baseSlots, curSlots, insts)
			if a.Relayout != c.relayout {
				t.Errorf("relayout %v, want %v", a.Relayout, c.relayout)
			}
			if !strings.Contains(a.Log, c.text) || !strings.HasPrefix(a.Notice, a.Log) {
				t.Errorf("log %q / notification %q should contain %q", a.Log, a.Notice, c.text)
			}
			var ports []int
			for _, h := range a.Events {
				if !strings.Contains(h.Text, c.text) {
					t.Errorf("the display event text of port %d, %q, should contain %q", h.Port, h.Text, c.text)
				}
				ports = append(ports, h.Port)
			}
			if fmt.Sprint(ports) != fmt.Sprint(c.ports) {
				t.Errorf("ports with display events %v, want %v", ports, c.ports)
			}
			if want := fmt.Sprintf("The monitors of ports %v are affected", c.ports); !strings.Contains(a.Notice, want) {
				t.Errorf("notification %q should contain %q", a.Notice, want)
			}
		})
	}
	// No layout in effect yet (serve has not run a relayout since it started): the current slots decide which monitors are affected, and a relayout follows
	ch := DiffMonitors(base, func() []geom.Monitor { m := planMons(); m[2].RefreshHz = 60; return m }())
	a := planDisplayChange(ch, nil, baseSlots, insts)
	if !a.Relayout || len(a.Events) != 1 || a.Events[0].Port != 9534 {
		t.Fatalf("no layout in effect: %+v", a)
	}
	// No instance affected: the notification only has the change
	a = planDisplayChange(ch, baseSlots, baseSlots, insts[:1])
	if a.Relayout || len(a.Events) != 0 || a.Notice != a.Log {
		t.Fatalf("no instance affected: %+v", a)
	}
}
