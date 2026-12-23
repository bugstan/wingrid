package winmgr

import (
	"fmt"

	"github.com/bugstan/wingrid/internal/geom"
)

const (
	RestoreDelayMS = 2000 // after leaving the slot / being minimized / maximized a window is restored only after this long without new activity, so as not to fight what the user is doing
	PlaceTolerance = 1    // a visible frame within this many pixels of the slot counts as in place
)

// Observe is one observation of an instance window.
type Observe struct {
	Iconic, Zoomed bool
	Frame          geom.Rect
}

func near(a, b geom.Rect) bool {
	d := func(x, y int) bool { return x-y <= PlaceTolerance && y-x <= PlaceTolerance }
	return d(a.X, b.X) && d(a.Y, b.Y) && d(a.W, b.W) && d(a.H, b.H)
}

// Misplaced reports whether the window needs a restore: minimized, maximized, or its visible frame is neither on the
// slot nor at the position read back at the last placement.
func Misplaced(o Observe, slot geom.Rect, placed *geom.Rect) bool {
	if o.Iconic || o.Zoomed {
		return true
	}
	if near(o.Frame, slot) {
		return false
	}
	return placed == nil || !near(o.Frame, *placed)
}

// ShouldRestore reports whether to restore now: not held, misplaced, and at least RestoreDelayMS since the last
// change (when it was found out of the slot, or a window event).
func ShouldRestore(now, lastChange int64, hold, misplaced bool) bool {
	return !hold && misplaced && now-lastChange >= RestoreDelayMS
}

// ForegroundStolen reports whether to give the foreground back to prev after placing or starting an instance window:
// only if the current foreground cur is one of our instance windows (ours; taken by us or by Chrome) and not prev. If
// the foreground is elsewhere (the user switched to another program meanwhile, or there is none for the moment)
// nothing is done, so as not to pull the user back to the window from before the placement; the same when prev is 0
// (unknown). Nor is it given back when the user clicked this instance window (or its taskbar button) during the
// placement; RestoreForeground decides that separately from the mouse hook (UserPicked).
func ForegroundStolen(prev, cur uintptr, ours func(uintptr) bool) bool {
	return prev != 0 && cur != 0 && cur != prev && ours(cur)
}

// FgMark is the foreground window noted before placing or starting an instance window (0 if unknown) and the time
// (GetTickCount). RestoreForeground treats only user clicks after it as "the user switched the foreground".
type FgMark struct {
	HWND uintptr
	Tick uint32
}

// NoActivateCandidate reports whether a new window should get WS_EX_NOACTIVATE at once: a visible top-level Chrome
// window (including popup windows, whose title may still be empty, so no title is required) that is not a tool
// window.
func NoActivateCandidate(w WinInfo) bool {
	return w.Visible && w.Class == "Chrome_WidgetWin_1" && w.ExStyle&WSExToolWindow == 0
}

// ForegroundVerdict is the result of checking a foreground event.
type ForegroundVerdict int

const (
	ForegroundUserClick   ForegroundVerdict = iota // activated by a user mouse click
	ForegroundReal                                 // not a user click, and the window really is the foreground now
	ForegroundTransient                            // not a user click, but the window is no longer the foreground when the event is processed (a brief flash or a false report)
	ForegroundUserShell                            // the user switched to the window with Alt+Tab / Task View (see ShellSwitch)
	ForegroundUserTaskbar                          // the user just clicked a taskbar button / thumbnail (see TaskbarClick)
	ForegroundReturned                             // the window was the foreground before one of serve's own dialogs or menus and is so again
)

// FgSource holds the clues to why an instance window became the foreground: the previous foreground window (recorded
// by the Tracker at the last EVENT_SYSTEM_FOREGROUND, without serve's own windows), the time since the last keyboard
// or mouse input, and the last mouse button press / release recorded by the low-level mouse hook (see MouseClick).
type FgSource struct {
	Prev       uintptr // previous foreground window; 0 if unknown
	PrevClass  string  // its window class name
	PrevExe    string  // executable name of its process (without path)
	InputAgoMS int64   // milliseconds from the last keyboard or mouse input before the event (GetLastInputInfo, this session) to the event; -1 if unavailable or if there was input after the event (the one before it cannot be known)
	// InputMouse means that input was a mouse action (move, wheel or button; same time as the last mouse action
	// recorded by the mouse hook), not the keyboard; false when the hook is not installed
	InputMouse bool
	// Down / Up are the last press and release of a mouse button (any button); AgoMS is -1 when the hook is not
	// installed or there was no click yet
	Down, Up MouseClick
}

// MouseClick is a mouse button action recorded by the low-level mouse hook (WH_MOUSE_LL): the top-level window it
// landed on (GA_ROOT at that position at the moment of the press / release), its class name and process, how many
// milliseconds before the foreground event it happened, and whether it was injected (SendInput etc., LLMHF_INJECTED);
// injected clicks do not count as user actions.
type MouseClick struct {
	AgoMS    int64 // -1: no record
	Down     bool  // true for a press, false for a release
	Root     uintptr
	Class    string
	Exe      string
	Injected bool
}

// UserClickMS is the time limit for attributing a foreground event to a user click: the window must become the
// foreground within this long after the mouse button action. Clicking a window activates it on the press, clicking a
// taskbar button on the release, both within tens of milliseconds; a program taking the foreground within 1 second
// after the user happened to click the same window / the taskbar is unlikely enough to ignore.
const UserClickMS = 1000

// recent reports whether the click was made by the user (not injected) within UserClickMS.
func (c MouseClick) recent() bool { return c.AgoMS >= 0 && c.AgoMS <= UserClickMS && !c.Injected }

func (c MouseClick) String() string {
	if c.AgoMS < 0 {
		return "none"
	}
	inj := ""
	if c.Injected {
		inj = ", injected"
	}
	return fmt.Sprintf("0x%X (%s, %s) %d ms earlier%s", c.Root, orUnknown(c.Class), orUnknown(c.Exe), c.AgoMS, inj)
}

// String describes the source for the log, such as "previous foreground 0x1234 (Shell_SecondaryTrayWnd,
// explorer.exe), last input 120 ms earlier".
func (s FgSource) String() string {
	prev := "previous foreground unknown"
	if s.Prev != 0 {
		prev = fmt.Sprintf("previous foreground 0x%X (%s, %s)", s.Prev, orUnknown(s.PrevClass), orUnknown(s.PrevExe))
	}
	if s.InputAgoMS < 0 {
		prev += ", time of the last input unavailable"
	} else {
		prev = fmt.Sprintf("%s, last input %d ms earlier", prev, s.InputAgoMS)
		if s.InputMouse {
			prev += " (mouse)"
		}
	}
	if s.Down.AgoMS < 0 && s.Up.AgoMS < 0 {
		return prev
	}
	return fmt.Sprintf("%s, last mouse press: %s, release: %s", prev, s.Down, s.Up)
}

func orUnknown(s string) string {
	if s == "" {
		return "?"
	}
	return s
}

// taskbarClasses are Explorer's clickable top-level taskbar windows: the taskbars of the primary / secondary monitors
// (the buttons are inside them) and the taskbar thumbnails (TaskListThumbnailWnd on Windows 10; on Windows 11
// thumbnails and hover previews are hosted by XamlExplorerHostIslandWindow).
var taskbarClasses = map[string]bool{
	"Shell_TrayWnd": true, "Shell_SecondaryTrayWnd": true, "TaskListThumbnailWnd": true, "XamlExplorerHostIslandWindow": true,
	"Dock": true, // macOS, see tracker_darwin.go
}

// TaskbarClick reports whether the user brought the instance window to the foreground by clicking a taskbar button /
// thumbnail: a non-injected mouse press or release landed on a taskbar window within UserClickMS (press and release
// are looked at separately, since the thumbnail may already be hidden at the release).
func TaskbarClick(s FgSource) bool {
	for _, c := range []MouseClick{s.Down, s.Up} {
		if c.recent() && isTaskbarClick(c) {
			return true
		}
	}
	return false
}

// isTaskbarClick reports whether the mouse button action landed on a taskbar window (regardless of time and
// injection).
func isTaskbarClick(c MouseClick) bool {
	return taskbarClasses[c.Class]
}

// ClickedOn reports whether a non-injected mouse press or release landed on hwnd within UserClickMS, i.e. the user
// clicked the instance window itself (both are checked: the press activates the window, and the user may have
// released the button before the event is processed, since WinEvents are delivered asynchronously).
func ClickedOn(s FgSource, hwnd uintptr) bool {
	for _, c := range []MouseClick{s.Down, s.Up} {
		if c.recent() && c.Root == hwnd {
			return true
		}
	}
	return false
}

// shellSwitchClasses are the Explorer windows that become the foreground first when switching windows with the
// keyboard: Alt+Tab (XamlExplorerHostIslandWindow on Windows 11, TaskSwitcherWnd in older versions), Task View
// (MultitaskingViewFrame) and the intermediate window during the switch (ForegroundStaging). They become the
// foreground while the user holds Alt+Tab, and on release Explorer makes the target window the foreground. The
// taskbar is not listed: clicks on taskbar buttons are recognized by click position from the mouse hook
// (TaskbarClick); otherwise "clicked an empty part of the taskbar, then a program took the foreground" would also
// pass for a user action.
var shellSwitchClasses = map[string]bool{
	"MultitaskingViewFrame": true, "XamlExplorerHostIslandWindow": true, "TaskSwitcherWnd": true, "ForegroundStaging": true,
	"AppSwitcher": true, // Command+Tab on macOS, see tracker_darwin.go
}

// ShellSwitchInputMS is how recent the keyboard or mouse input must be for a switch through Explorer: from releasing
// Alt to the target window becoming the foreground usually takes only a few hundred milliseconds.
const ShellSwitchInputMS = 1500

// ShellSwitch reports whether the user switched to the instance window with Alt+Tab or Task View: the previous
// foreground is one of these switcher windows, and the user really made a choice within ShellSwitchInputMS before the
// event: keyboard input (releasing Alt, Enter, arrow keys etc.; the last input is not a mouse action), or a
// non-injected mouse press / release on one of these switcher windows (clicking a thumbnail in Task View / Alt+Tab).
// Just moving the mouse does not count: GetLastInputInfo counts mouse moves as input, and a program taking the
// foreground while the user idly moves the mouse in Task View must not pass for a user switch.
func ShellSwitch(s FgSource) bool {
	if !shellSwitchClasses[s.PrevClass] {
		return false
	}
	if s.InputAgoMS >= 0 && s.InputAgoMS <= ShellSwitchInputMS && !s.InputMouse {
		return true
	}
	for _, c := range []MouseClick{s.Down, s.Up} {
		if c.AgoMS >= 0 && c.AgoMS <= ShellSwitchInputMS && !c.Injected && shellSwitchClasses[c.Class] {
			return true
		}
	}
	return false
}

// JudgeForeground checks a foreground event of hwnd against the current foreground window cur and the clues src. User
// click: the hook recorded a non-injected click on this window within 1 second. Otherwise only if the window really
// is the foreground now does it go on to tell apart a taskbar click (TaskbarClick), a keyboard switch (ShellSwitch),
// the return from a dialog of serve (ForegroundReturned) and activation by a program (ForegroundReal, notifies).
func JudgeForeground(hwnd, cur uintptr, src FgSource) ForegroundVerdict {
	switch {
	case ClickedOn(src, hwnd):
		return ForegroundUserClick
	case cur != hwnd:
		return ForegroundTransient
	case TaskbarClick(src):
		return ForegroundUserTaskbar
	case ShellSwitch(src):
		return ForegroundUserShell
	case src.Prev == hwnd:
		return ForegroundReturned
	}
	return ForegroundReal
}
