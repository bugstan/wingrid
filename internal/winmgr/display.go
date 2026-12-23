package winmgr

// Merging of monitor information (platform independent; the Win32 queries such as QueryDisplayConfig are in
// display_windows.go).

import (
	"fmt"
	"sync"

	"github.com/bugstan/wingrid/internal/geom"
)

// displayInfo is the refresh rate, output, name and EDID information of a monitor (by GDI device name).
type displayInfo struct {
	refresh float64
	output  uint32
	name    string
	vendor  string
	id      string // device instance (geom.MonitorInstanceID)
	tgtRead bool   // target information was read (DisplayConfigGetDeviceInfo target name succeeded)
	wmm     int    // physical size (mm), 0 if unavailable
	hmm     int
}

// displayLink is the refresh rate and output type last read for a monitor from QueryDisplayConfig.
type displayLink struct {
	refresh float64
	output  uint32
}

// lastLinks holds the last displayLink read for each monitor by GDI device name.
var lastLinks = struct {
	mu sync.Mutex
	m  map[string]displayLink
}{m: map[string]displayLink{}}

// applyDisplayInfo fills in refresh rate, adapter, output type, name and EDID information of the monitors from the
// QueryDisplayConfig result cfg (by GDI device name) and the adapter names. A monitor missing from cfg
// (QueryDisplayConfig fails while the secure desktop is in front during a session lock, or in the middle of a display
// mode change) keeps the refresh rate and output type last read for that device name, so that the signature of the
// display settings does not change and pass for a display settings change. Name, EDID and identity (ID, TargetRead)
// are not kept but treated as unreadable (the device name may belong to another monitor by now, see
// geom.Monitor.IdentityKnown). A refresh rate that was never read falls back to settingsRefresh (integer Hz from
// EnumDisplaySettings).
func applyDisplayInfo(mons []geom.Monitor, cfg map[string]displayInfo, adapters map[string]string,
	settingsRefresh func(device string) float64, maxRefresh func(m geom.Monitor) float64) {
	lastLinks.mu.Lock()
	defer lastLinks.mu.Unlock()
	for i := range mons {
		m := &mons[i]
		if info, ok := cfg[m.Device]; ok {
			lastLinks.m[m.Device] = displayLink{info.refresh, info.output}
			m.RefreshHz = geom.RoundHz(info.refresh)
			m.Output = geom.OutputName(info.output)
			m.Name = info.name
			m.Vendor = info.vendor
			m.ID = info.id
			m.TargetRead = info.tgtRead
			m.SizeInch = geom.DiagonalInch(info.wmm, info.hmm)
		} else if l, ok := lastLinks.m[m.Device]; ok {
			m.RefreshHz = geom.RoundHz(l.refresh)
			m.Output = geom.OutputName(l.output)
		}
		m.Builtin = geom.IsBuiltinOutput(m.Output)
		if m.RefreshHz == 0 {
			m.RefreshHz = settingsRefresh(m.Device)
		}
		m.Adapter = adapters[m.Device]
		m.MaxRefreshHz = maxRefresh(*m)
	}
}

// maxRefreshKey is the cache key of maxRefresh (enumerating all modes is slow, so it is cached by key): device name,
// resolution, adapter, plus the monitor's identity (device instance) and output type, because another monitor or
// another connector under the same device name supports different modes and must be enumerated again.
func maxRefreshKey(m geom.Monitor) string {
	return fmt.Sprintf("%s|%d|%d|%s|%s|%s", m.Device, m.Bounds.W, m.Bounds.H, m.Adapter, m.ID, m.Output)
}
