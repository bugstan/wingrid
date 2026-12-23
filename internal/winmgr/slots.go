package winmgr

// Fixed slots for development instances (WINGRID_SLOTS): they replace the slots computed from the monitors and put a
// development instance's windows into some corner of the primary monitor, without taking slots of the default
// instance.

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/i18n"
	"github.com/bugstan/wingrid/internal/layout"
)

// SlotSpec is a fixed slot: a rectangle (physical pixels) and optionally its monitor (decided by position if empty).
type SlotSpec struct {
	Rect   geom.Rect
	Device string
}

// If SlotRects is not empty, Take uses it instead of the result of geom.ComputeSlots; set only by internal/config at
// process start.
var SlotRects []SlotSpec

// PrimaryDefaultYield reports whether the primary monitor is yielded by default: yes when slots are computed from the
// monitors (nothing is assigned there until it is opened with reclaim); no when a development instance gives its
// slots with WINGRID_SLOTS (they may be on the primary monitor, or off screen and attributed to it), where yield /
// reclaim treat the primary like any other monitor. Both the rules in Take and the bookkeeping in layout.ApplyYield
// branch on it; yield / reclaim only take effect if the two agree.
func PrimaryDefaultYield() bool { return len(SlotRects) == 0 }

// ParseSlotRects parses "x,y,w,h[@DISPLAYn][;...]" (physical pixels); width and height must be positive. @DISPLAYn
// attributes the slot to that monitor (its refresh rate and other allocation constraints apply), so a slot can be off
// screen without disturbing the user.
func ParseSlotRects(s string) ([]SlotSpec, error) {
	var out []SlotSpec
	for i, part := range strings.Split(s, ";") {
		dev := ""
		if at := strings.LastIndex(part, "@"); at >= 0 {
			dev = strings.TrimSpace(part[at+1:])
			if dev == "" {
				return nil, fmt.Errorf(i18n.T("slot %d %q has no monitor name after @", "第 %d 个格子 %q 的 @ 后缺少显示器名"), i+1, part)
			}
			part = part[:at]
		}
		f := strings.Split(part, ",")
		if len(f) != 4 {
			return nil, fmt.Errorf(i18n.T("slot %d %q should be x,y,w,h", "第 %d 个格子 %q 应为 x,y,w,h"), i+1, part)
		}
		var v [4]int
		for j, x := range f {
			n, err := strconv.Atoi(strings.TrimSpace(x))
			if err != nil {
				return nil, fmt.Errorf(i18n.T("slot %d %q: not an integer: %q", "第 %d 个格子 %q 不是整数：%q"), i+1, part, x)
			}
			v[j] = n
		}
		if v[2] <= 0 || v[3] <= 0 {
			return nil, fmt.Errorf(i18n.T("slot %d %q: width and height must be positive", "第 %d 个格子 %q 宽高须为正"), i+1, part)
		}
		out = append(out, SlotSpec{Rect: geom.Rect{X: v[0], Y: v[1], W: v[2], H: v[3]}, Device: dev})
	}
	return out, nil
}

// FixedSlots turns the given rectangles into slots numbered from 1. The monitor is the one given with @ (if
// connected), otherwise the one that fully contains the rectangle (the first one if none does); logical size and
// viewport are estimated with geom.DeviceScale (like geom.ComputeSlots).
func FixedSlots(specs []SlotSpec, mons []geom.Monitor) (slots []geom.Slot, notes []string) {
	notes = append(notes, i18n.T("slots come from WINGRID_SLOTS (development instance), not computed from the monitors", "格子由 WINGRID_SLOTS 指定（开发实例），不按显示器计算"))
	for i, sp := range specs {
		r := sp.Rect
		var m geom.Monitor
		if len(mons) > 0 {
			m = mons[0]
		}
		found := false
		for _, c := range mons {
			if sp.Device != "" && c.Device == sp.Device {
				m, found = c, true
				break
			}
		}
		if sp.Device != "" && !found {
			notes = append(notes, fmt.Sprintf(i18n.T("slot %d: %s is not connected, monitor decided by position", "格子 %d 指定的 %s 未连接，按位置判断显示器"), i+1, sp.Device))
		}
		for _, c := range mons {
			if found {
				break
			}
			if geom.Intersect(r, c.Bounds) == r {
				m = c
				break
			}
		}
		lw, lh := int(float64(r.W)/geom.UnitScale()), int(float64(r.H)/geom.UnitScale())
		slots = append(slots, geom.Slot{
			No: i + 1, Device: m.Device, Rect: r,
			Logical:  geom.Size{W: lw, H: lh},
			Viewport: geom.ViewportOf(r.W, r.H),
		})
	}
	return slots, notes
}

// Reservation is a slot taken by a registered instance. The window cannot be seen while minimized or on another
// virtual desktop, but the slot still belongs to the instance (it will be restored there) and must not be assigned to
// another one.
type Reservation struct {
	Slot int
	PID  uint32
}

// WithoutReserved removes from free the slots held by registered instances (order kept); registrations of PIDs in
// self do not count (an instance ignores itself when picking a slot).
func WithoutReserved(free []geom.Slot, res []Reservation, self map[uint32]bool) []geom.Slot {
	if len(res) == 0 {
		return free
	}
	held := map[int]bool{}
	for _, r := range res {
		if !self[r.PID] {
			held[r.Slot] = true
		}
	}
	out := make([]geom.Slot, 0, len(free))
	for _, sl := range free {
		if !held[sl.No] {
			out = append(out, sl)
		}
	}
	return out
}

// yieldMemo remembers the yield decisions across the snapshots of this process (in serve every snapshot updates it
// through Take).
var yieldMemo layout.YieldMemo

// effectiveYield returns the monitors that actually get no slots (device names) and notes about them. yielded are the
// explicit yield records (geom.Monitor.PrimaryKey, see layout.YieldedDevices), primaryOpen the primary monitors
// opened with reclaim, primaryDefault whether the primary monitor is yielded by default (PrimaryDefaultYield). The
// fixed slots of a development instance may be on the primary monitor or off screen (attributed to it), so there the
// primary is not yielded by default, only explicitly (consistent with the bookkeeping in layout.ApplyYield). When a
// monitor's identity cannot be read, the decision from the last time it could be read is kept (yieldMemo, see
// layout.YieldMemo).
func effectiveYield(mons []geom.Monitor, yielded, primaryOpen []string, primaryDefault bool) (eff, notes []string) {
	eff, explicit := yieldMemo.Effective(mons, yielded, primaryOpen) // yield records (DISPLAYn@device instance) converted to current device names
	if !primaryDefault {
		eff = explicit
	}
	for _, d := range eff {
		name := d
		for _, m := range mons {
			if m.Device == d {
				name = m.Label
				if m.Primary && !slices.Contains(explicit, d) {
					notes = append(notes, name+i18n.T(" is the primary monitor, yielded by default, no slots assigned (open it with reclaim)", " 是主屏，默认让出，不分配格子（reclaim 开放）"))
					name = ""
				}
			}
		}
		if name != "" {
			notes = append(notes, name+i18n.T(" is yielded, no slots assigned", " 已让出，不分配格子"))
		}
	}
	return eff, notes
}
