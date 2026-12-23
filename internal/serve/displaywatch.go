package serve

// Debounced watch for changes of the monitor settings (platform-independent). Each periodic check of serve (about every 3 seconds) samples
// the monitors (refresh rate, scale, resolution, work area, connected / disconnected, adapter). A change takes effect only when the settings
// differ from those last in effect and two consecutive samples (at least 2 seconds apart) agree, about 3 to 6 seconds after the change.
// This polling is the only place where monitor changes are detected (no system messages such as WM_DISPLAYCHANGE). For what follows a change, see planDisplayChange.

import (
	"fmt"
	"sort"
	"strings"

	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/i18n"
)

const displaySettleMS = 2000

type displayWatch struct {
	applied   []geom.Monitor
	appliedOK bool
	pending   string
	pendingAt int64
}

// displaySig is the signature of the monitor settings (independent of order).
func displaySig(mons []geom.Monitor) string {
	parts := make([]string, 0, len(mons))
	for _, m := range mons {
		parts = append(parts, fmt.Sprintf("%s|%v|%v|%v|%d|%.2f|%s|%s", m.Device, m.Primary, m.Bounds, m.Work, m.DPI, m.RefreshHz, m.Adapter, m.Output))
	}
	sort.Strings(parts)
	return strings.Join(parts, ";")
}

// observe records a sample. When ok, changes are the changes that took effect and at is when they were first observed (Unix milliseconds).
func (w *displayWatch) observe(mons []geom.Monitor, now int64) (changes []MonitorChange, at int64, ok bool) {
	sig := displaySig(mons)
	if !w.appliedOK {
		w.applied, w.appliedOK = mons, true
		return nil, 0, false
	}
	if sig == displaySig(w.applied) {
		w.pending = ""
		return nil, 0, false
	}
	if sig != w.pending {
		w.pending, w.pendingAt = sig, now
		return nil, 0, false
	}
	if now-w.pendingAt < displaySettleMS {
		return nil, 0, false
	}
	changes = DiffMonitors(w.applied, mons)
	at = w.pendingAt
	w.applied, w.pending = mons, ""
	return changes, at, true
}

// MonitorChange is a settings change of one monitor; Device is never empty. Topology means connected / disconnected (affects all slots).
type MonitorChange struct {
	Device   string
	Text     string
	Topology bool
}

// DiffMonitors compares two sets of monitor settings and returns the readable changes (sorted by device name).
func DiffMonitors(old, cur []geom.Monitor) []MonitorChange {
	byDev := func(ms []geom.Monitor) map[string]geom.Monitor {
		out := map[string]geom.Monitor{}
		for _, m := range ms {
			out[m.Device] = m
		}
		return out
	}
	o, c := byDev(old), byDev(cur)
	var out []MonitorChange
	for d, m := range c {
		p, ok := o[d]
		if !ok {
			out = append(out, MonitorChange{Device: d, Text: fmt.Sprintf(i18n.T("%s connected (%d×%d, %s Hz)", "%s 新接入（%d×%d，%s Hz）"), d, m.Bounds.W, m.Bounds.H, hzText(m.RefreshHz)), Topology: true})
			continue
		}
		var parts []string
		if p.RefreshHz != m.RefreshHz {
			parts = append(parts, fmt.Sprintf(i18n.T("refresh rate %s → %s Hz", "刷新率 %s → %s Hz"), hzText(p.RefreshHz), hzText(m.RefreshHz)))
		}
		if p.DPI != m.DPI {
			parts = append(parts, fmt.Sprintf(i18n.T("scale %d%% → %d%%", "缩放 %d%% → %d%%"), int(p.Scale*100+0.5), int(m.Scale*100+0.5)))
		}
		if p.Bounds.W != m.Bounds.W || p.Bounds.H != m.Bounds.H {
			parts = append(parts, fmt.Sprintf(i18n.T("resolution %d×%d → %d×%d", "分辨率 %d×%d → %d×%d"), p.Bounds.W, p.Bounds.H, m.Bounds.W, m.Bounds.H))
		}
		if p.Bounds.X != m.Bounds.X || p.Bounds.Y != m.Bounds.Y || p.Work != m.Work {
			parts = append(parts, i18n.T("position or work area changed", "位置或工作区变化"))
		}
		if p.Primary != m.Primary {
			parts = append(parts, i18n.T("primary monitor setting changed", "主屏设置变化"))
		}
		if p.Adapter != m.Adapter || p.Output != m.Output {
			parts = append(parts, fmt.Sprintf(i18n.T("adapter %s/%s → %s/%s", "适配器 %s/%s → %s/%s"), p.Adapter, p.Output, m.Adapter, m.Output))
		}
		if len(parts) > 0 {
			out = append(out, MonitorChange{Device: d, Text: d + " " + strings.Join(parts, i18n.T(", ", "，"))})
		}
	}
	for d := range o {
		if _, ok := c[d]; !ok {
			out = append(out, MonitorChange{Device: d, Text: d + i18n.T(" disconnected", " 已断开"), Topology: true})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Device < out[j].Device })
	return out
}

func hzText(hz float64) string {
	if hz <= 0 {
		return i18n.T("unknown", "未知")
	}
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", hz), "0"), ".")
}

// affectedBy reports whether the changes affect a slot's monitor (connecting / disconnecting affects all).
func affectedBy(changes []MonitorChange, device string) (string, bool) {
	var texts []string
	hit := false
	for _, c := range changes {
		if c.Topology || c.Device == device {
			hit = true
			texts = append(texts, c.Text)
		}
	}
	return strings.Join(texts, i18n.T("; ", "；")), hit
}

// displayInst is a registered instance at the time a monitor change takes effect. Slot is the registered slot number. Evacuating means it is waiting
// to be moved (it could not be moved after a monitor change and stays where it is). WindowDev is the monitor its main window is on now (empty when minimized, off screen or unknown).
type displayInst struct {
	Port       int
	Slot       int
	Evacuating bool
	WindowDev  string
}

// displayHit is an instance that gets a display event, with the event text.
type displayHit struct {
	Port int
	Text string
}

// displayAffected decides which instances the changes affect, by the monitor of their slot; slots is the layout in effect (from before the change, or already laid out again for it).
// The slot number of an instance waiting to be moved still belongs to the layout from before it got stuck, and in slots the same number may be on another monitor, so such an instance is judged by the monitor its window is on now.
// When the slot is not in that layout, or the window's monitor of a waiting instance is unknown, there is nothing to judge by and the instance counts as affected (with all changes in the text).
func displayAffected(changes []MonitorChange, slots []geom.Slot, insts []displayInst) []displayHit {
	var all []string
	for _, c := range changes {
		all = append(all, c.Text)
	}
	var out []displayHit
	for _, in := range insts {
		dev, ok := in.WindowDev, in.WindowDev != ""
		if !in.Evacuating {
			var sl geom.Slot
			sl, ok = geom.FindSlot(slots, in.Slot)
			dev = sl.Device
		}
		if text, hit := affectedBy(changes, dev); hit || !ok {
			if !ok {
				text = strings.Join(all, i18n.T("; ", "；"))
			}
			out = append(out, displayHit{Port: in.Port, Text: text})
		}
	}
	return out
}

// displayActions is what observeDisplays does once a change of monitor settings takes effect: write the log line (Log); record display events for the
// affected instances (Events, timed when the change was first observed; recordings are judged invalid by them); send the "Monitor settings changed" notification
// (Notice); run a relayout if the slots changed (Relayout: relayout moves instances to the new slots, queues those that do not fit, updates the layout in effect and
// sends its own notification); and finally always wake the allocation queue.
type displayActions struct {
	Log      string
	Events   []displayHit
	Notice   string
	Relayout bool
}

// planDisplayChange works out the actions for a monitor change that took effect. applied is the layout in effect (the slots of the last relayout; empty when serve has
// not run one since it started, then current decides which monitors are affected), current are all slots computed from the current monitors, insts the registered instances.
func planDisplayChange(changes []MonitorChange, applied, current []geom.Slot, insts []displayInst) displayActions {
	texts := make([]string, 0, len(changes))
	for _, c := range changes {
		texts = append(texts, c.Text)
	}
	a := displayActions{Log: strings.Join(texts, i18n.T("; ", "；")), Relayout: !slotsEqual(applied, current)}
	// Registered slot numbers belong to the layout in effect (before the relayout), so look up the monitor in that slot table; instances waiting to be moved are judged by their window's monitor (displayAffected)
	slots := applied
	if len(slots) == 0 {
		slots = current
	}
	a.Events = displayAffected(changes, slots, insts)
	a.Notice = a.Log
	if len(a.Events) > 0 {
		ports := make([]int, 0, len(a.Events))
		for _, h := range a.Events {
			ports = append(ports, h.Port)
		}
		a.Notice += fmt.Sprintf(i18n.T(". The monitors of ports %v are affected; recordings made during this time are judged invalid", "。端口 %v 所在显示器受影响，这段时间的录帧会被判为作废"), ports)
	}
	return a
}

func slotsEqual(a, b []geom.Slot) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].No != b[i].No || a[i].Device != b[i].Device || a[i].Rect != b[i].Rect {
			return false
		}
	}
	return true
}
