package winmgr

import (
	"testing"

	"github.com/bugstan/wingrid/internal/geom"
)

// QueryDisplayConfig fails while the session is locked (cfg is nil): refresh rate and output type (parts of the
// display settings signature) must keep the values last read, otherwise a false "display settings changed" follows
// after debouncing and every instance gets a display event. The identity (device instance, TargetRead) is still
// treated as unreadable and left to IdentityKnown.
func TestApplyDisplayInfoQueryFailure(t *testing.T) {
	lastLinks.m = map[string]displayLink{}
	sample := func(cfg map[string]displayInfo) []geom.Monitor {
		mons := []geom.Monitor{
			{Device: "DISPLAY1", Primary: true, Bounds: geom.Rect{W: 2560, H: 1600}},
			{Device: "DISPLAY2", Bounds: geom.Rect{X: 2560, W: 2560, H: 1440}},
		}
		applyDisplayInfo(mons, cfg, map[string]string{"DISPLAY1": "GPU", "DISPLAY2": "GPU"},
			func(string) float64 { return 60 }, // EnumDisplaySettings only has integer Hz
			func(geom.Monitor) float64 { return 165 })
		return mons
	}
	ok := sample(map[string]displayInfo{
		"DISPLAY1": {refresh: 59.94, output: 0x80000000, name: "Built-in", id: "AUO1\\1", tgtRead: true},
		"DISPLAY2": {refresh: 143.98, output: 10, name: "AOC", id: "AOC2\\2", tgtRead: true},
	})
	locked := sample(nil)
	for i := range ok {
		a, b := ok[i], locked[i]
		if a.RefreshHz != b.RefreshHz || a.Output != b.Output || a.Builtin != b.Builtin || a.Adapter != b.Adapter {
			t.Errorf("%s: the sample while locked differs from the normal one: refresh rate %v → %v, output %q → %q, built-in %v → %v", a.Device, a.RefreshHz, b.RefreshHz, a.Output, b.Output, a.Builtin, b.Builtin)
		}
		if b.ID != "" || b.TargetRead {
			t.Errorf("%s: identity should not be kept when unreadable: ID %q TargetRead %v", b.Device, b.ID, b.TargetRead)
		}
	}
	// A monitor that was never read still falls back to the refresh rate of EnumDisplaySettings
	mons := []geom.Monitor{{Device: "DISPLAY9", Bounds: geom.Rect{W: 1920, H: 1080}}}
	applyDisplayInfo(mons, nil, nil, func(string) float64 { return 75 }, func(geom.Monitor) float64 { return 0 })
	if mons[0].RefreshHz != 75 || mons[0].Output != "" {
		t.Errorf("monitor never read: %+v", mons[0])
	}
}

// The cache of maxRefresh must not live forever: with another monitor (different device instance) or another
// connector (different output type) under the same GDI device name, resolution and adapter, the highest supported
// refresh rate may differ and must be enumerated again; otherwise allocation keeps judging "can it be raised" by the
// old monitor.
func TestMaxRefreshKeyFollowsMonitor(t *testing.T) {
	base := geom.Monitor{Device: "DISPLAY2", Bounds: geom.Rect{W: 2560, H: 1440}, Adapter: "GPU", Output: "hdmi", ID: "AOC2702\\5&1a2b&0&UID4353"}
	other := base
	other.ID = "DELA1B2\\5&1a2b&0&UID4353"
	cable := base
	cable.Output = "displayport"
	for name, m := range map[string]geom.Monitor{"another monitor": other, "another connector": cable} {
		if maxRefreshKey(m) == maxRefreshKey(base) {
			t.Errorf("%s: the cache key did not change (%s), the old monitor's highest refresh rate would be reused", name, maxRefreshKey(m))
		}
	}
	same := base
	same.RefreshHz = 60 // only the current refresh rate changes: same monitor and resolution, same mode table, still a cache hit
	if maxRefreshKey(same) != maxRefreshKey(base) {
		t.Error("changing only the current refresh rate should not change the cache key")
	}
}
