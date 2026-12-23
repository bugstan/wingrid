// Package ui is the tray UI of wingrid: tray icon and context menu, self-drawn hover popup panel, task dialog and balloon
// notifications.
//
// This file and layout.go / canvas.go / menu.go / icon.go are pure logic (data model, layout, colors, software rasterizer, menu
// structure, icon decoding) and can be tested on Linux. Win32 calls are in *_windows.go; ui_other.go has stubs for other platforms.
package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/i18n"
)

// Slot states (SlotView.Kind).
const (
	KindFree     = "free"     // free
	KindInstance = "instance" // occupied by an instance
	KindUser     = "user"     // occupied by a user window
	KindHold     = "hold"     // auto-restore paused for the instance
	KindBad      = "bad"      // error (window off its slot, placing failed and so on)
	KindYielded  = "yielded"  // its monitor is yielded
)

// ScreenView is one monitor in the "Slots" diagram of the popup panel (all monitors, including the primary and those not open or
// yielded).
type ScreenView struct {
	Device  string    // DISPLAYn, matches SlotView.Monitor
	Key     string    // monitor identity key (geom.Monitor.PrimaryKey; empty if the identity could not be read): the "Monitors" menu commands find the monitor by it, so renumbering cannot hit the wrong one
	Rect    geom.Rect // work area (physical pixels); determines the relative position and size of the monitors
	Caption string    // label below the diagram: position · model · refresh rate (such as "Center · AOC M27Q100 · 120Hz"), one line per part
	Name    string    // full name in the menu, such as "Center · AOC M27Q100 (27", primary, DISPLAY5)"
	Primary bool
	Yielded bool // no slots are assigned: yielded, or the primary monitor is not open (it is yielded by default)
	// Bounds is the full monitor (physical pixels), SizeInch the EDID diagonal in inches (0 if unknown). If all monitors have a
	// size, the diagram shows their relative physical sizes.
	Bounds   geom.Rect
	SizeInch float64
}

// SlotView is one slot in the popup panel; Rect is in physical pixels and only used for relative positions within the monitor.
type SlotView struct {
	No      int
	Monitor string
	Rect    geom.Rect
	Kind    string
}

// InstView is one instance.
type InstView struct {
	Port, Slot                 int
	Owner, Status, Version     string
	Uptime, Idle               time.Duration
	Hold, Keep                 bool
	LastRequest, CleanupStatus string
}

// LockView is one lock; an empty Holder means it is free.
type LockView struct {
	Name, Holder string
	Queue        int
}

// Snapshot is all data of the UI at one moment, supplied by the caller's snap callback.
type Snapshot struct {
	CleanupMode    string
	CleanupMinutes int
	ServeUptime    time.Duration
	Slots          []SlotView
	Instances      []InstView
	Locks          []LockView
	Notices        []string // the latest 3
	// Screens are all monitors (the diagram draws each one; the "Monitors" menu lists yield / reclaim / open for them).
	Screens []ScreenView
	Title   string // title of the popup panel; "wingrid" if empty (the tray fills in Options.Tip; a development instance shows its own title)
}

// Actions are the callbacks of the menu items.
// They all run in new goroutines (not on the UI thread) and may call Tray.Confirm / Notify.
type Actions struct {
	Keep                                                        func(port int, keep bool)
	Cleanup                                                     func(mode string, minutes int)
	Hold, Release, Peek, Close                                  func(port int)
	PlaceAll, Reap, PauseAll, ResumeAll, OpenLog, OpenDir, Quit func()
	Yield, Reclaim                                              func(monitor string)
}

// ResolveDark decides whether to use dark colors: follows the system, dark only if AppsUseLightTheme=0 was read, light if it
// could not be read.
func ResolveDark(appsUseLight uint32, ok bool) bool {
	return ok && appsUseLight == 0
}

// FormatDur formats a duration compactly: 45s, 12m, 3h 05m, 2d 3h.
func FormatDur(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	s := int64(d / time.Second)
	switch {
	case s < 60:
		return fmt.Sprintf(i18n.T("%ds", "%d秒"), s)
	case s < 3600:
		return fmt.Sprintf(i18n.T("%dm", "%d分"), s/60)
	case s < 86400:
		return fmt.Sprintf(i18n.T("%dh %02dm", "%d时%02d分"), s/3600, s%3600/60)
	}
	return fmt.Sprintf(i18n.T("%dd %dh", "%d天%d时"), s/86400, s%86400/3600)
}

// ShortVersion strips a prefix such as "Chrome/" and keeps the version number.
func ShortVersion(v string) string {
	if i := strings.LastIndexByte(v, '/'); i >= 0 {
		return v[i+1:]
	}
	return v
}

// LockLabel turns a lock name into UI text: rec becomes Recording, others stay as they are.
func LockLabel(name string) string {
	if name == "rec" {
		return i18n.T("Recording", "录帧")
	}
	return name
}

// fixedLocks are the locks always shown in the popup panel (as free if missing from the snapshot).
var fixedLocks = []string{"rec"}

// DisplayLocks returns the locks to show in the popup panel: the fixed recording lock first, then the other locks of the snapshot in
// their original order.
func DisplayLocks(ls []LockView) []LockView {
	by := map[string]LockView{}
	for _, l := range ls {
		by[l.Name] = l
	}
	out := make([]LockView, 0, len(ls)+len(fixedLocks))
	for _, n := range fixedLocks {
		l, ok := by[n]
		if !ok {
			l = LockView{Name: n}
		}
		out = append(out, l)
	}
	for _, l := range ls {
		if !contains(fixedLocks, l.Name) {
			out = append(out, l)
		}
	}
	return out
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

// InstLabel is the menu title of an instance: "Slot 2 agentA 9534"; "Slot ?" without a slot, the owner is omitted if empty.
func InstLabel(in InstView) string {
	slot := i18n.T("Slot ?", "格子?")
	if in.Slot > 0 {
		slot = fmt.Sprintf(i18n.T("Slot %d", "格子%d"), in.Slot)
	}
	if in.Owner == "" {
		return fmt.Sprintf("%s %d", slot, in.Port)
	}
	return fmt.Sprintf("%s %s %d", slot, in.Owner, in.Port)
}

// IsCJK reports whether a character is drawn with the Chinese font (Microsoft YaHei UI): CJK text, full-width punctuation and symbols.
func IsCJK(r rune) bool {
	switch {
	case r >= 0x2E80 && r <= 0x9FFF, // radicals, punctuation, kana, bopomofo, CJK unified ideographs
		r >= 0xAC00 && r <= 0xD7AF,
		r >= 0xF900 && r <= 0xFAFF,
		r >= 0xFE30 && r <= 0xFE4F,
		r >= 0xFF00 && r <= 0xFFEF, // full-width forms
		r >= 0x20000 && r <= 0x3FFFF:
		return true
	}
	return false
}

// TextRun is a piece of text in one font.
type TextRun struct {
	Text string
	CJK  bool
}

// SplitRuns splits text into runs of Chinese / Western characters, drawn with Microsoft YaHei UI and Segoe UI Variable.
func SplitRuns(s string) []TextRun {
	var out []TextRun
	var b strings.Builder
	cur := false
	for i, r := range s {
		c := IsCJK(r)
		if i > 0 && c != cur && b.Len() > 0 {
			out = append(out, TextRun{b.String(), cur})
			b.Reset()
		}
		cur = c
		b.WriteRune(r)
	}
	if b.Len() > 0 {
		out = append(out, TextRun{b.String(), cur})
	}
	return out
}
