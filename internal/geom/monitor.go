package geom

// Human-readable monitor names: by arrangement "Left / Center / Right" or "Top / Middle / Bottom" (otherwise "Screen 1", "Screen 2" and so on
// from left to right), plus EDID vendor and model, physical size and the primary and built-in marks, with DISPLAYn kept as a note. Commands
// (yield, reclaim and so on) find a monitor by position name, "Screen N", model or DISPLAYn.

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/bugstan/wingrid/internal/i18n"
)

// Position names. ResolveMonitor accepts them in both languages whatever language is selected.
var (
	horizontalNames = []i18n.Text{{En: "Left", Zh: "左屏"}, {En: "Center", Zh: "中屏"}, {En: "Right", Zh: "右屏"}}
	verticalNames   = []i18n.Text{{En: "Top", Zh: "上屏"}, {En: "Middle", Zh: "中屏"}, {En: "Bottom", Zh: "下屏"}}
	primaryName     = i18n.Text{En: "primary", Zh: "主屏"}
)

// samePosition reports whether the normalized user input key names position pos, in either language.
func samePosition(pos, key string) bool {
	if pos == "" {
		return false
	}
	if normName(pos) == key {
		return true
	}
	for _, names := range [][]i18n.Text{horizontalNames, verticalNames} {
		for _, n := range names {
			if n.String() == pos && (normName(n.En) == key || normName(n.Zh) == key) {
				return true
			}
		}
	}
	return false
}

// Annotate fills in Position and Label of every monitor (in place) from the arrangement. Two or three monitors purely side by side (sorted by x
// they do not overlap horizontally; touching is not overlapping) are "Left / Right" or "Left / Center / Right"; purely stacked ones are
// "Top / Bottom" or "Top / Middle / Bottom"; anything else (one monitor, more than three, mixed arrangements such as an L shape) is
// "Screen 1", "Screen 2" and so on in leftToRight order. Whatever the position names are, ResolveMonitor also accepts "Screen N" with the
// same numbering.
func Annotate(mons []Monitor) {
	order := leftToRight(mons)
	var names []i18n.Text
	if n := len(mons); n == 2 || n == 3 {
		switch {
		case apart(mons, func(r Rect) (int, int) { return r.X, r.W }):
			names = horizontalNames
		case apart(mons, func(r Rect) (int, int) { return r.Y, r.H }):
			names = verticalNames
			order = sortedBy(mons, func(r Rect) (int, int) { return r.Y, r.X })
		}
		if n == 2 && names != nil {
			names = []i18n.Text{names[0], names[2]}
		}
	}
	for rank, i := range order {
		if names != nil {
			mons[i].Position = names[rank].String()
		} else {
			mons[i].Position = fmt.Sprintf(i18n.T("Screen %d", "屏 %d"), rank+1)
		}
		mons[i].Label = mons[i].DisplayName()
	}
}

// sortedBy returns the monitor indexes in ascending order of key (primary key, secondary key).
func sortedBy(mons []Monitor, key func(Rect) (int, int)) []int {
	idx := make([]int, len(mons))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool {
		a1, a2 := key(mons[idx[a]].Bounds)
		b1, b2 := key(mons[idx[b]].Bounds)
		if a1 != b1 {
			return a1 < b1
		}
		return a2 < b2
	})
	return idx
}

// leftToRight returns the numbering order of "Screen N": by x of Bounds from left to right, for equal x by y from top to bottom.
func leftToRight(mons []Monitor) []int {
	return sortedBy(mons, func(r Rect) (int, int) { return r.X, r.Y })
}

// apart reports whether the monitors do not overlap in the direction given by span (start, length): sorted by start, each begins at or after the end of the previous one.
func apart(mons []Monitor, span func(Rect) (int, int)) bool {
	idx := sortedBy(mons, span)
	for k := 1; k < len(idx); k++ {
		ps, pl := span(mons[idx[k-1]].Bounds)
		if s, _ := span(mons[idx[k]].Bounds); s < ps+pl {
			return false
		}
	}
	return true
}

// Model is the vendor code plus the model (such as "AOC M27Q100"). The vendor is not repeated when the model already starts with it; if one is missing only the other is returned, and it is empty if both are.
func (m Monitor) Model() string {
	name := strings.TrimSpace(m.Name)
	switch {
	case m.Vendor == "":
		return name
	case name == "":
		return m.Vendor
	case strings.HasPrefix(strings.ToUpper(name), strings.ToUpper(m.Vendor)):
		return name
	}
	return m.Vendor + " " + name
}

// NominalInch rounds inches to one decimal the way nominal monitor sizes usually are: first to 0.01, then to 0.1
// (15.548 → 15.55 → 15.6, 26.955 → 26.96 → 27, 23.798 → 23.8). Rounding directly to 0.1 would turn a 15.6-inch panel into 15.5.
func NominalInch(in float64) float64 {
	if in <= 0 {
		return 0
	}
	c := math.Round(in * 100) // hundredths of an inch
	return math.Floor((c+5)/10) / 10
}

// InchText is the size in inches as text: one decimal by NominalInch, none for whole numbers (27, 15.6); empty if unknown.
func InchText(in float64) string {
	if in <= 0 {
		return ""
	}
	return strconv.FormatFloat(NominalInch(in), 'f', -1, 64)
}

// DisplayName is the full human-readable name, such as "Center · AOC M27Q100 (27", primary, DISPLAY5)" or "Right · AUO (15.6", built-in, DISPLAY1)".
// Without a position name (Annotate not called) or a model, that part is left out.
func (m Monitor) DisplayName() string {
	var b strings.Builder
	b.WriteString(m.Position)
	if md := m.Model(); md != "" {
		if b.Len() > 0 {
			b.WriteString(" · ")
		}
		b.WriteString(md)
	}
	var notes []string
	if t := InchText(m.SizeInch); t != "" {
		notes = append(notes, fmt.Sprintf(i18n.T("%s\"", "%s 寸"), t))
	}
	if m.Primary {
		notes = append(notes, primaryName.String())
	}
	if m.Builtin {
		notes = append(notes, i18n.T("built-in", "内置屏"))
	}
	notes = append(notes, m.Device)
	sep, format := i18n.T(", ", "，"), i18n.T("%s (%s)", "%s（%s）")
	if b.Len() == 0 {
		if len(notes) == 1 {
			return m.Device
		}
		return fmt.Sprintf(format, m.Device, strings.Join(notes[:len(notes)-1], sep))
	}
	return fmt.Sprintf(format, b.String(), strings.Join(notes, sep))
}

// Ref is a short reference: "Right (DISPLAY1)" if there is a position name, otherwise the device name. Used where a brief mention is enough, such as the next step in an error message.
func (m Monitor) Ref() string {
	if m.Position == "" {
		return m.Device
	}
	return fmt.Sprintf(i18n.T("%s (%s)", "%s（%s）"), m.Position, m.Device)
}

// normName normalizes a monitor name for comparison: drops the \\.\ prefix and all white space, and converts to upper case.
func normName(s string) string {
	s = strings.TrimPrefix(strings.TrimSpace(s), `\\.\`)
	return strings.ToUpper(strings.Join(strings.Fields(s), ""))
}

// ResolveMonitor finds a monitor by name: DISPLAYn (case-insensitive, optionally with \\.\), a position name in either language (left, center,
// right, top, middle, bottom, or "screen N", with or without the space; "screen N" is numbered by leftToRight and also accepted when the
// position names are different), "primary", or a model (Model, the EDID model name or the vendor code, ignoring case and spaces). These
// kinds are matched exactly in this order, and finally by a part of the model. Several matches or none give an error listing the monitors.
// A name containing "@" is a monitor identity key (PrimaryKey), matched exactly by device instance.
// Annotate must have been called on mons.
func ResolveMonitor(mons []Monitor, q string) (Monitor, error) {
	if dev, id, ok := strings.Cut(q, "@"); ok {
		// A monitor identity key (PrimaryKey, used by the tray menu): match by device instance rather than DISPLAYn, because monitors may have been renumbered since the menu was built.
		for _, m := range mons {
			if id != "" && m.ID == id || id == "" && m.ID == "" && m.Device == dev {
				return m, nil
			}
		}
		return Monitor{}, fmt.Errorf(i18n.T("this monitor (formerly %s) is gone or was renumbered; reopen the menu", "这块显示器（原 %s）已不在或已重新编号，请重新打开菜单"), dev)
	}
	key := normName(q)
	if key == "" {
		return Monitor{}, errors.New(i18n.T("missing monitor name (such as left, center, right, a model name or DISPLAY1)", "缺少显示器名（如 左屏、中屏、右屏、型号或 DISPLAY1）"))
	}
	rankOf := map[string]int{} // device name -> number in "Screen N"
	for rank, i := range leftToRight(mons) {
		rankOf[mons[i].Device] = rank + 1
	}
	tiers := []func(Monitor) bool{
		func(m Monitor) bool { return normName(m.Device) == key },
		func(m Monitor) bool {
			n := strconv.Itoa(rankOf[m.Device])
			return samePosition(m.Position, key) || key == "SCREEN"+n || key == "屏"+n
		},
		func(m Monitor) bool {
			return (key == normName(primaryName.En) || key == normName(primaryName.Zh)) && m.Primary
		},
		func(m Monitor) bool {
			return m.Name != "" && normName(m.Name) == key || m.Model() != "" && normName(m.Model()) == key || m.Vendor != "" && normName(m.Vendor) == key
		},
		func(m Monitor) bool { return m.Model() != "" && strings.Contains(normName(m.Model()), key) },
	}
	for _, match := range tiers {
		var hit []Monitor
		for _, m := range mons {
			if match(m) {
				hit = append(hit, m)
			}
		}
		switch {
		case len(hit) == 1:
			return hit[0], nil
		case len(hit) > 1:
			var names []string
			for _, m := range hit {
				names = append(names, m.DisplayName())
			}
			return Monitor{}, fmt.Errorf(i18n.T("%q matches several monitors: %s; use the position or DISPLAYn instead", "%q 对应多块显示器：%s；请改用位置名或 DISPLAYn"), strings.TrimSpace(q), strings.Join(names, i18n.T("; ", "；")))
		}
	}
	var names []string
	for _, m := range mons {
		names = append(names, m.DisplayName())
	}
	return Monitor{}, fmt.Errorf(i18n.T("no such monitor: %s (present: %s)", "没有这块显示器：%s（现有：%s）"), strings.TrimSpace(q), strings.Join(names, i18n.T("; ", "；")))
}

// IsBuiltinOutput reports whether an output type (short name from OutputName) is a built-in panel: internal, edp or lvds.
func IsBuiltinOutput(out string) bool { return out == "internal" || out == "edp" || out == "lvds" }

// VendorFromEDID decodes bytes 8 and 9 of the EDID (big-endian, three 5-bit letters, 1 = A) into the vendor code; empty if invalid.
func VendorFromEDID(hi, lo byte) string {
	v := uint16(hi)<<8 | uint16(lo)
	var out [3]byte
	for i, sh := range []uint{10, 5, 0} {
		c := (v >> sh) & 0x1F
		if c < 1 || c > 26 {
			return ""
		}
		out[i] = byte('A' + c - 1)
	}
	return string(out[:])
}

// ParseEDID reads the vendor code and the physical size (mm) from the EDID base block. It takes the millimeters of the first detailed timing
// descriptor (bytes 54 to 71) if there is one and its size is not 0, otherwise the maximum image size in bytes 21 and 22 (cm) times 10 (if
// either is 0 the size counts as unknown, see DiagonalInch). It makes no corrections for detailed timings that wrongly use cm: on the three
// monitors of the test machine (EDID read from the registry on 2026-10-02) both sizes agree. ok is false for a wrong header or fewer than 128 bytes.
func ParseEDID(b []byte) (vendor string, wmm, hmm int, ok bool) {
	if len(b) < 128 || string(b[:8]) != "\x00\xff\xff\xff\xff\xff\xff\x00" {
		return "", 0, 0, false
	}
	vendor = VendorFromEDID(b[8], b[9])
	d := b[54:72]
	if d[0] != 0 || d[1] != 0 { // only a nonzero pixel clock makes it a detailed timing descriptor
		wmm = int(d[12]) | int(d[14]>>4)<<8
		hmm = int(d[13]) | int(d[14]&0x0F)<<8
	}
	if wmm == 0 || hmm == 0 {
		wmm, hmm = int(b[21])*10, int(b[22])*10
	}
	return vendor, wmm, hmm, true
}

// DiagonalInch computes the diagonal in inches from width and height in mm (one decimal by NominalInch; 344×194 mm gives 15.6); 0 if either is 0.
func DiagonalInch(wmm, hmm int) float64 {
	if wmm <= 0 || hmm <= 0 {
		return 0
	}
	return NominalInch(math.Hypot(float64(wmm), float64(hmm)) / 25.4)
}

// EDIDRegKey turns the device path of a QueryDisplayConfig target (\\?\DISPLAY#AOC2702#5&1a2b&0&UID4353#{e6f07b5f-…}) into the registry key
// under HKLM that holds the EDID (SYSTEM\CurrentControlSet\Enum\DISPLAY\AOC2702\5&1a2b&0&UID4353\Device Parameters); empty if the format is wrong.
func EDIDRegKey(devicePath string) string {
	id := MonitorInstanceID(devicePath)
	if id == "" {
		return ""
	}
	return `SYSTEM\CurrentControlSet\Enum\DISPLAY\` + id + `\Device Parameters`
}

// MonitorInstanceID extracts the device instance of a monitor from the device path of a QueryDisplayConfig target
// (\\?\DISPLAY#AOC2702#5&1a2b&0&UID4353#{…} gives AOC2702\5&1a2b&0&UID4353: the EDID model code plus the instance number of the monitor on this
// connector); empty if the format is wrong.
func MonitorInstanceID(devicePath string) string {
	p := strings.TrimPrefix(devicePath, `\\?\`)
	parts := strings.Split(p, "#")
	if len(parts) < 3 || !strings.EqualFold(parts[0], "DISPLAY") || parts[1] == "" || parts[2] == "" {
		return ""
	}
	return parts[1] + `\` + parts[2]
}

// PrimaryKey is the key for state recorded per monitor (yield records, records of the primary monitor being opened): the GDI device name plus
// the identity of the monitor (device instance ID), such as "DISPLAY5@AOC2702\5&1a2b&0&UID4353". It stands for the physical monitor, not for
// DISPLAYn: when another monitor gets the same DISPLAYn after changing docks or replugging, the key differs and the record does not apply to it
// (for example, a different monitor that becomes the primary one is still yielded by default).
func (m Monitor) PrimaryKey() string { return m.Device + "@" + m.ID }

// IdentityKnown reports whether the identity of this monitor was read this time (a device instance, or target information without one).
// If not, PrimaryKey is a temporary fallback that differs from the usual key of the same monitor, so it must not be used to decide whether the
// primary monitor changed, nor be stored as a record of the primary monitor being opened.
func (m Monitor) IdentityKnown() bool { return m.ID != "" || m.TargetRead }

// OnAnyMonitor reports whether a rectangle intersects any monitor, including the primary one; windows completely off screen do not count.
func OnAnyMonitor(r Rect, mons []Monitor) bool {
	for _, m := range mons {
		if Intersect(r, m.Bounds).Area() > 0 {
			return true
		}
	}
	return false
}
