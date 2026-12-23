package ui

// Structure of the context menu (pure logic): builds the menu tree from a snapshot. Every clickable item carries a command, and
// the system side calls the function in Actions for it (Actions.run).

import (
	"fmt"
	"sort"
	"strings"

	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/i18n"
)

// CmdKind is the kind of a menu command.
type CmdKind int

const (
	CmdNone CmdKind = iota
	CmdHold
	CmdRelease
	CmdPeek
	CmdClose
	CmdYield
	CmdReclaim
	CmdPauseAll
	CmdResumeAll
	CmdPlaceAll
	CmdReap
	CmdOpenLog
	CmdOpenDir
	CmdQuit
	CmdCleanup
	CmdKeep
)

// Cmd is a menu command; Port / Monitor only matter for instance / monitor commands.
type Cmd struct {
	Kind    CmdKind
	Port    int
	Monitor string
	Mode    string
	Minutes int
	Keep    bool
}

// MenuItem is a menu item: a submenu if Sub is not empty; a plain item with ID 0 is not clickable (grayed).
type MenuItem struct {
	ID        int
	Label     string
	Checked   bool
	Disabled  bool
	Separator bool
	Sub       []MenuItem
	Cmd       Cmd
}

// menuText escapes & in menu texts (it would otherwise be taken as a mnemonic prefix).
func menuText(s string) string { return strings.ReplaceAll(s, "&", "&&") }

// BuildMenu builds the menu tree from a snapshot and returns the commands by ID (IDs are assigned in order from 1).
func BuildMenu(s Snapshot) ([]MenuItem, map[int]Cmd) {
	cmds := map[int]Cmd{}
	item := func(label string, c Cmd, checked bool) MenuItem {
		id := len(cmds) + 1
		cmds[id] = c
		return MenuItem{ID: id, Label: menuText(label), Checked: checked, Cmd: c}
	}
	sep := MenuItem{Separator: true}
	var m []MenuItem
	for _, in := range s.Instances {
		m = append(m, MenuItem{Label: menuText(InstLabel(in)), Sub: []MenuItem{
			{Label: menuText(in.LastRequest), Disabled: true},
			{Label: menuText(in.CleanupStatus), Disabled: true},
			sep,
			item(i18n.T("Keep until closed manually", "保留到手动关闭"), Cmd{Kind: CmdKeep, Port: in.Port, Keep: !in.Keep}, in.Keep),
			func() MenuItem {
				if in.Hold {
					return item(i18n.T("Pause auto-restore", "暂停自动归位"), Cmd{Kind: CmdRelease, Port: in.Port}, true)
				}
				return item(i18n.T("Pause auto-restore", "暂停自动归位"), Cmd{Kind: CmdHold, Port: in.Port}, false)
			}(),
			item(i18n.T("View in foreground", "调到前台查看"), Cmd{Kind: CmdPeek, Port: in.Port}, false),
			sep,
			item(i18n.T("Close", "关闭"), Cmd{Kind: CmdClose, Port: in.Port}, false),
		}})
	}
	if len(s.Instances) == 0 {
		m = append(m, MenuItem{Label: i18n.T("(no instances)", "（没有实例）"), Disabled: true})
	}
	m = append(m, sep, MenuItem{Label: i18n.T("Monitors", "显示器"), Sub: monitorMenu(s, item)})
	mode, minutes := s.CleanupMode, s.CleanupMinutes
	if mode == "" {
		mode = "blank"
	}
	if minutes == 0 {
		minutes = 30
	}
	m = append(m, MenuItem{Label: i18n.T("Auto cleanup", "自动清理"), Sub: []MenuItem{
		item(i18n.T("Blank instances only", "仅空白实例"), Cmd{Kind: CmdCleanup, Mode: "blank", Minutes: minutes}, mode == "blank"),
		item(i18n.T("All instances without new requests", "所有无新请求实例"), Cmd{Kind: CmdCleanup, Mode: "idle", Minutes: minutes}, mode == "idle"), sep,
		item(i18n.T("30 minutes", "30 分钟"), Cmd{Kind: CmdCleanup, Mode: mode, Minutes: 30}, minutes == 30),
		item(i18n.T("1 hour", "1 小时"), Cmd{Kind: CmdCleanup, Mode: mode, Minutes: 60}, minutes == 60),
		item(i18n.T("2 hours", "2 小时"), Cmd{Kind: CmdCleanup, Mode: mode, Minutes: 120}, minutes == 120),
	}})
	m = append(m, sep,
		item(i18n.T("Pause auto-restore for all", "全部暂停归位"), Cmd{Kind: CmdPauseAll}, false),
		item(i18n.T("Resume auto-restore for all", "全部恢复"), Cmd{Kind: CmdResumeAll}, false),
		item(i18n.T("Restore all", "全部归位"), Cmd{Kind: CmdPlaceAll}, false),
		item(i18n.T("Clean up leftover instances", "清理遗留实例"), Cmd{Kind: CmdReap}, false),
		sep,
		item(i18n.T("Open log", "打开日志"), Cmd{Kind: CmdOpenLog}, false),
		item(i18n.T("Open data directory", "打开数据目录"), Cmd{Kind: CmdOpenDir}, false),
		sep,
		item(i18n.T("Quit", "退出"), Cmd{Kind: CmdQuit}, false),
	)
	return m, cmds
}

// monitorMenu is the "Monitors" submenu with all monitors ordered from left to right: "Reclaim" (checked) for a yielded one,
// "Open" for a primary monitor that is not open, "Yield" for the others.
func monitorMenu(s Snapshot, item func(string, Cmd, bool) MenuItem) []MenuItem {
	if len(s.Screens) == 0 {
		return []MenuItem{{Label: i18n.T("(no monitors)", "（没有显示器）"), Disabled: true}}
	}
	var out []MenuItem
	for _, sc := range sortedScreens(s.Screens) {
		name, ref := sc.Name, sc.Key // find the monitor by identity; fall back to the device name if the identity could not be read
		if ref == "" {
			ref = sc.Device
		}
		switch {
		case sc.Primary && sc.Yielded:
			out = append(out, item(fmt.Sprintf(i18n.T("Open primary monitor %s", "开放主屏 %s"), name), Cmd{Kind: CmdReclaim, Monitor: ref}, false))
		case sc.Yielded:
			out = append(out, item(fmt.Sprintf(i18n.T("Reclaim %s", "收回 %s"), name), Cmd{Kind: CmdReclaim, Monitor: ref}, true))
		default:
			out = append(out, item(fmt.Sprintf(i18n.T("Yield %s", "让出 %s"), name), Cmd{Kind: CmdYield, Monitor: ref}, false))
		}
	}
	return out
}

// sortedScreens sorts the monitors from left to right (by x, then y) without changing the input slice.
func sortedScreens(in []ScreenView) []ScreenView {
	out := append([]ScreenView(nil), in...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Rect.X != out[j].Rect.X {
			return out[i].Rect.X < out[j].Rect.X
		}
		return out[i].Rect.Y < out[j].Rect.Y
	})
	return out
}

// run runs the callback of a menu command in a new goroutine.
func (a Actions) run(c Cmd) {
	var f func()
	switch c.Kind {
	case CmdKeep:
		f = func() { a.Keep(c.Port, c.Keep) }
	case CmdHold:
		f = func() { a.Hold(c.Port) }
	case CmdRelease:
		f = func() { a.Release(c.Port) }
	case CmdPeek:
		f = func() { a.Peek(c.Port) }
	case CmdClose:
		f = func() { a.Close(c.Port) }
	case CmdYield:
		f = func() { a.Yield(c.Monitor) }
	case CmdReclaim:
		f = func() { a.Reclaim(c.Monitor) }
	case CmdPauseAll:
		f = a.PauseAll
	case CmdResumeAll:
		f = a.ResumeAll
	case CmdPlaceAll:
		f = a.PlaceAll
	case CmdReap:
		f = a.Reap
	case CmdOpenLog:
		f = a.OpenLog
	case CmdOpenDir:
		f = a.OpenDir
	case CmdCleanup:
		f = func() { a.Cleanup(c.Mode, c.Minutes) }
	case CmdQuit:
		f = a.Quit
	}
	go f()
}

// PlacePopup computes the position of the popup panel: next to the tray icon, opening toward the work area (clear of the taskbar)
// and entirely inside the work area. anchor is the icon rectangle, work / mon are the work area and full bounds of the icon's
// monitor, gap is the distance to the icon / taskbar.
func PlacePopup(anchor, work, mon geom.Rect, w, h, gap int) geom.Rect {
	// Which side the taskbar is on: the side where the work area is inset from the monitor bounds. With an auto-hidden taskbar
	// (work area equals the bounds), take the screen edge closest to the icon.
	edge := ""
	switch {
	case work.Bottom() < mon.Bottom():
		edge = "bottom"
	case work.Y > mon.Y:
		edge = "top"
	case work.X > mon.X:
		edge = "left"
	case work.Right() < mon.Right():
		edge = "right"
	default:
		cx, cy := anchor.X+anchor.W/2, anchor.Y+anchor.H/2
		d := map[string]int{"bottom": mon.Bottom() - cy, "top": cy - mon.Y, "left": cx - mon.X, "right": mon.Right() - cx}
		edge = "bottom"
		for _, e := range []string{"top", "left", "right"} {
			if d[e] < d[edge] {
				edge = e
			}
		}
	}
	var x, y int
	switch edge {
	case "bottom":
		x, y = anchor.X+anchor.W/2-w/2, min(anchor.Y, work.Bottom())-gap-h
	case "top":
		x, y = anchor.X+anchor.W/2-w/2, max(anchor.Bottom(), work.Y)+gap
	case "left":
		x, y = max(anchor.Right(), work.X)+gap, anchor.Y+anchor.H/2-h/2
	case "right":
		x, y = min(anchor.X, work.Right())-gap-w, anchor.Y+anchor.H/2-h/2
	}
	x = max(work.X+gap, min(x, work.Right()-gap-w))
	y = max(work.Y+gap, min(y, work.Bottom()-gap-h))
	return geom.Rect{X: x, Y: y, W: w, H: h}
}
