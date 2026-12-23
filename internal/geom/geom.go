// Package geom has the pure geometry of monitors and slots: slot computation, viewports, overlap and occupancy, naming and
// finding monitors.
package geom

import (
	"fmt"
	"sort"

	"github.com/bugstan/wingrid/internal/i18n"
)

// Rect is a rectangle in physical pixels (the process is per-monitor DPI aware V2, so all Win32 coordinates share these pixels). On macOS the
// unit is the point (see UsePoints); wherever this package says physical pixels, read points there.
type Rect struct {
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"w"`
	H int `json:"h"`
}

// Size is a width and height (the unit is stated at the field that uses it).
type Size struct {
	W int `json:"w"`
	H int `json:"h"`
}

func (r Rect) Area() int64 { return int64(max(r.W, 0)) * int64(max(r.H, 0)) }

func (r Rect) Right() int  { return r.X + r.W }
func (r Rect) Bottom() int { return r.Y + r.H }

// Intersect returns the intersection of two rectangles; width and height are 0 when they do not intersect.
func Intersect(a, b Rect) Rect {
	x1, y1 := max(a.X, b.X), max(a.Y, b.Y)
	x2, y2 := min(a.Right(), b.Right()), min(a.Bottom(), b.Bottom())
	if x2 <= x1 || y2 <= y1 {
		return Rect{X: x1, Y: y1}
	}
	return Rect{X: x1, Y: y1, W: x2 - x1, H: y2 - y1}
}

// OccupyRatio: a window occupies a slot when it covers more than this share of the slot's area.
// 10% ignores a few pixels of a neighboring window's shadow or edge, yet detects a window that was moved in by only a corner.
const OccupyRatio = 0.10

// OverlapRatio is the overlap of window and slot as a share of the slot's area.
func OverlapRatio(win, slot Rect) float64 {
	a := slot.Area()
	if a == 0 {
		return 0
	}
	return float64(Intersect(win, slot).Area()) / float64(a)
}

// Occupies reports whether a window occupies a slot.
func Occupies(win, slot Rect) bool { return OverlapRatio(win, slot) > OccupyRatio }

// DeviceScale is the device scale forced on instances (--force-device-scale-factor). It comes from the configuration (SetView) and does
// not depend on the monitor scale, so every monitor renders the same. deviceScaleFactor should equal it when a viewport is emulated over
// CDP: otherwise a CDP screenshot temporarily re-renders the whole view at the ratio of the two (the window flickers and the layout in the
// screenshot is off by about 1 physical pixel), and screencast frames come out at the actual scale of the window.
var DeviceScale = DefaultDeviceScale

// Defaults of the viewport and the scale.
const (
	DefaultDeviceScale = 1.5
	DefaultViewportW   = 400
	DefaultViewportH   = 800
	// MacViewportH is the default height on macOS: with the tab strip, 800 would not fit on the screen of a MacBook.
	MacViewportH = 700
)

// ViewportW and ViewportH are the page viewport (CSS pixels) every slot must fit at least. They come from the configuration (SetView).
var (
	ViewportW = DefaultViewportW
	ViewportH = DefaultViewportH
)

// SetView sets the device scale and the minimum viewport; values out of range return an error. Call it only at startup, before other goroutines start.
func SetView(scale float64, w, h int) error {
	// Below 1, Chrome may maximize a small window; below a width of about 162, the window hits Chrome's minimum width and sticks out of the slot.
	if !(scale >= 1 && scale <= 4) {
		return fmt.Errorf(i18n.T("scale %v is out of range (1 to 4)", "缩放 %v 超出范围（1～4）"), scale)
	}
	if w < 200 || w > 4000 || h < 100 || h > 4000 {
		return fmt.Errorf(i18n.T("viewport %d×%d is out of range (width 200 to 4000, height 100 to 4000)", "视口 %d×%d 超出范围（宽 200～4000，高 100～4000）"), w, h)
	}
	DeviceScale, ViewportW, ViewportH = scale, w, h
	return nil
}

// points is set on macOS.
var points bool

// UsePoints selects the coordinates of macOS: window positions and sizes are in points, whatever DeviceScale is, and one point is one CSS
// pixel. Call it only at startup.
func UsePoints() { points = true }

// UnitScale is the number of coordinate units (physical pixels, points on macOS) per CSS pixel.
func UnitScale() float64 {
	if points {
		return 1
	}
	return DeviceScale
}

// Normal Chrome windows on macOS (points): height of the tab strip and the toolbar, and the smallest size of a window.
const (
	macFrameH = 87
	macMinW   = 500
	macMinH   = 375
)

// Limits of app windows (--app) and the required viewport. An app window has no tab strip and no address bar; its minimum width is only that
// of the title bar buttons (measured: a window 200 logical pixels wide can still be placed), so it is not a constraint.
// Page viewport (CSS pixels) = (slot in physical pixels - window frame and title bar) / DeviceScale, rounded down. Frame and title bar vary
// with DeviceScale; the formulas are fitted to measurements on Windows 11 with Chrome 159 at scales 1, 1.25, 1.5, 1.75, 2, 3 and 4:
// the estimate is never larger than the measured viewport and at most 2 pixels smaller.

// FramePhysW is the visible window width minus the page viewport width (physical pixels).
func FramePhysW() float64 {
	if points {
		return 0
	}
	return 10*DeviceScale - 8
}

// FramePhysH is the visible window height minus the page viewport height (physical pixels).
func FramePhysH() float64 {
	if points {
		return macFrameH
	}
	return 32 * DeviceScale
}

// SlotGap is the gap between adjacent slots (physical pixels, horizontal and vertical); there is none along the edges of the work area.
// A monitor that would fit fewer slots because of the gaps gets none (the number of slots comes first).
const SlotGap = 4

// ViewportOf estimates the page viewport (CSS pixels) of an app window in a slot of the given size in physical pixels.
func ViewportOf(w, h int) Size {
	return Size{W: int((float64(w) - FramePhysW()) / UnitScale()), H: int((float64(h) - FramePhysH()) / UnitScale())}
}

// Monitor is one monitor. Bounds and Work are in physical pixels, Scale is DPI/96.
// RefreshHz is the current refresh rate (the rational of QueryDisplayConfig rounded to two decimals, such as 59.94; 0 if unknown),
// Adapter the display adapter name (such as Intel(R) Iris(R) Xe Graphics or DisplayLink USB Device), Output the output type (see OutputName)
// and Name the monitor name.
type Monitor struct {
	Device    string  `json:"device"`
	Primary   bool    `json:"primary"`
	Bounds    Rect    `json:"bounds"`
	Work      Rect    `json:"work"`
	DPI       int     `json:"dpi"`
	Scale     float64 `json:"scale"`
	RefreshHz float64 `json:"refreshHz"`
	// MaxRefreshHz is the highest refresh rate supported at the current resolution (whole Hz; 0 if unknown); error messages use it to tell whether the rate can be raised.
	MaxRefreshHz float64 `json:"maxRefreshHz,omitempty"`
	Adapter      string  `json:"adapter,omitempty"`
	Output       string  `json:"output,omitempty"`
	Name         string  `json:"name,omitempty"`
	// Vendor is the EDID vendor code (three capital letters, such as AOC or AUO), SizeInch the diagonal in inches derived from the physical size
	// in the EDID (0 if unknown), Builtin a built-in panel such as a laptop screen (output type internal, edp or lvds).
	Vendor   string  `json:"vendor,omitempty"`
	SizeInch float64 `json:"sizeInch,omitempty"`
	Builtin  bool    `json:"builtin,omitempty"`
	// ID is the device instance of the monitor (from the device path of the QueryDisplayConfig target, such as AOC2702\5&1a2b&0&UID4353, see
	// MonitorInstanceID). It identifies the physical monitor and its connector; the GDI device name DISPLAYn cannot serve as an identity because
	// it is reassigned to other monitors after replugging or changing docks. Empty if unknown.
	ID string `json:"id,omitempty"`
	// TargetRead reports that the QueryDisplayConfig target information of this monitor (name, EDID, device instance) was read this time.
	// When it cannot be read (the secure desktop is in front while the session is locked, a display mode change is under way and so on), ID, Name,
	// Vendor and SizeInch are empty and PrimaryKey falls back to a key that differs from the usual one, so it cannot tell whether the primary
	// monitor changed (see IdentityKnown).
	TargetRead bool `json:"-"`
	// Position is the name by arrangement (Left / Center / Right, Top / Middle / Bottom, otherwise Screen 1, Screen 2 and so on), Label the full
	// display name (see DisplayName). Both are filled in by Annotate.
	Position string `json:"position,omitempty"`
	Label    string `json:"label,omitempty"`
}

// RoundHz rounds a refresh rate to two decimals (119.880 → 119.88).
func RoundHz(hz float64) float64 { return float64(int(hz*100+0.5)) / 100 }

// HzTolerance is the tolerance when checking a refresh rate against a minimum. NTSC rates such as 119.88 and 59.94 count as 120 and 60; when
// QueryDisplayConfig fails, EnumDisplaySettings gives only an integer rounded down (119.88 → 119), so the tolerance has to be 1.
const HzTolerance = 1.0

// MeetsHz reports whether a refresh rate meets a minimum (min ≤ 0 means no requirement; an unknown rate does not meet any requirement).
func MeetsHz(hz, min float64) bool { return min <= 0 || hz > 0 && hz+HzTolerance >= min }

// OutputName turns DISPLAYCONFIG_VIDEO_OUTPUT_TECHNOLOGY into a short name. indirect is an indirect display driver (DisplayLink USB monitors, wireless or virtual monitors and the like).
func OutputName(v uint32) string {
	switch v {
	case 0x80000000:
		return "internal"
	case 0:
		return "vga"
	case 4:
		return "dvi"
	case 5:
		return "hdmi"
	case 6:
		return "lvds"
	case 10:
		return "displayport"
	case 11:
		return "edp"
	case 15:
		return "miracast"
	case 16:
		return "indirect"
	case 17:
		return "indirect-virtual"
	case 18:
		return "usb-tunnel"
	}
	return fmt.Sprintf("other(%d)", int32(v))
}

// Landscape reports whether the work area is at least as wide as it is high.
func (m Monitor) Landscape() bool { return m.Work.W >= m.Work.H }

// Slot is one window slot. Rect is where the visible frame of the window (DWM extended frame bounds) should be, in physical pixels.
type Slot struct {
	No       int    `json:"slot"`
	Device   string `json:"device"`
	Rect     Rect   `json:"rect"`
	Logical  Size   `json:"logical"`  // size of the slot in logical pixels (at DeviceScale)
	Viewport Size   `json:"viewport"` // estimated page viewport (CSS pixels)
}

// cellFits reports whether a slot of the given size in physical pixels fits the required viewport.
func cellFits(w, h int) bool {
	if points && (w < macMinW || h < macMinH) {
		return false
	}
	v := ViewportOf(w, h)
	return v.W >= ViewportW && v.H >= ViewportH
}

// span divides total into n equal parts with gap between them and returns the relative start and the length of part i. The remainder stays in the slots (it goes to the later ones).
func span(total, n, gap, i int) (int, int) {
	avail := total - (n-1)*gap
	a, b := avail*i/n, avail*(i+1)/n
	return a + i*gap, b - a
}

// bestGrid returns the columns, rows and gap that give the most slots in a work area. Width and height are independent: each takes the largest
// number of parts that still fit the viewport (divided evenly without gaps). It then checks that every slot still fits with gaps of SlotGap;
// if not, this monitor gets no gaps (the number of slots comes first). Returns 0, 0 when not even one slot fits.
func bestGrid(w, h int) (cols, rows, gap int) {
	for c := 1; c <= w && cellFits(w/c, h); c++ {
		cols = c
	}
	for r := 1; r <= h && cellFits(w, h/r); r++ {
		rows = r
	}
	if cols == 0 || rows == 0 {
		return 0, 0, 0
	}
	// The smallest slot after dividing: the remainder goes to the later slots, so the first one is the smallest.
	_, cw := span(w, cols, SlotGap, 0)
	_, ch := span(h, rows, SlotGap, 0)
	if cellFits(cw, ch) {
		gap = SlotGap
	}
	return cols, rows, gap
}

// ComputeSlots computes the slots from the current monitors. Every monitor, including the primary one, has its work area divided evenly into the
// most slots that fit the required viewport (at DeviceScale), with gaps of SlotGap physical pixels between adjacent slots (none along the
// edges of the work area, and none at all on a monitor that would then fit fewer slots).
// Numbering: non-primary landscape monitors first (sorted by x, then y), then non-primary portrait ones, the primary monitor last; within a
// monitor row by row from left to right. Whether the primary monitor can be used depends on the yield state (yielded by default, see
// layout.EffectiveYielded); it is numbered last so that opening it does not change the slot numbers of the others.
// notes are explanations for people.
func ComputeSlots(mons []Monitor) (slots []Slot, notes []string) {
	var land, port, prim []Monitor
	for _, m := range mons {
		switch {
		case m.Primary:
			prim = append(prim, m)
		case m.Landscape():
			land = append(land, m)
		default:
			port = append(port, m)
		}
	}
	byPos := func(ms []Monitor) {
		sort.SliceStable(ms, func(i, j int) bool {
			if ms[i].Bounds.X != ms[j].Bounds.X {
				return ms[i].Bounds.X < ms[j].Bounds.X
			}
			return ms[i].Bounds.Y < ms[j].Bounds.Y
		})
	}
	byPos(land)
	byPos(port)
	no := 1
	add := func(ms []Monitor) {
		for _, m := range ms {
			s := UnitScale()
			kind := i18n.T("portrait", "竖屏")
			if m.Landscape() {
				kind = i18n.T("landscape", "横屏")
			}
			if m.Primary {
				kind = primaryName.String()
			}
			cols, rows, gap := bestGrid(m.Work.W, m.Work.H)
			if cols == 0 {
				notes = append(notes, fmt.Sprintf(i18n.T("%s: %s, work area at scale %.1f is %dx%d logical pixels, too small for one slot (required viewport %dx%d), so it has no slots",
					"%s（%s，工作区按 %.1f 倍为逻辑 %dx%d）装不下一个格子（视口需 %dx%d），不切"),
					m.Ref(), kind, s, int(float64(m.Work.W)/s), int(float64(m.Work.H)/s), ViewportW, ViewportH))
				continue
			}
			if gap == 0 && cols*rows > 1 {
				notes = append(notes, fmt.Sprintf(i18n.T("%s: %[3]d×%[4]d slots do not fit with %[2]d-pixel gaps, so its slots have no gaps", "%s 留 %d 像素缝后装不下 %d×%d 格，该屏格子之间不留缝"), m.Ref(), SlotGap, cols, rows))
			}
			for r := range rows {
				for c := range cols {
					x, w := span(m.Work.W, cols, gap, c)
					y, h := span(m.Work.H, rows, gap, r)
					rc := Rect{X: m.Work.X + x, Y: m.Work.Y + y, W: w, H: h}
					slots = append(slots, Slot{
						No: no, Device: m.Device, Rect: rc,
						Logical:  Size{W: int(float64(w) / s), H: int(float64(h) / s)},
						Viewport: ViewportOf(w, h),
					})
					no++
				}
			}
		}
	}
	add(land)
	add(port)
	add(prim)
	return slots, notes
}

// FindSlot looks up a slot by number.
func FindSlot(slots []Slot, no int) (Slot, bool) {
	for _, s := range slots {
		if s.No == no {
			return s, true
		}
	}
	return Slot{}, false
}

// FreeSlots returns the slots not occupied by any window, in ascending order.
func FreeSlots(slots []Slot, wins []Rect) []Slot {
	var free []Slot
	for _, s := range slots {
		used := false
		for _, w := range wins {
			if Occupies(w, s.Rect) {
				used = true
				break
			}
		}
		if !used {
			free = append(free, s)
		}
	}
	sort.Slice(free, func(i, j int) bool { return free[i].No < free[j].No })
	return free
}

// CurrentSlot returns the slot a window is in: the one with the largest overlap above the occupancy threshold, or 0.
func CurrentSlot(win Rect, slots []Slot) int {
	best, bestNo := OccupyRatio, 0
	for _, s := range slots {
		if r := OverlapRatio(win, s.Rect); r > best {
			best, bestNo = r, s.No
		}
	}
	return bestNo
}
