package winmgr

import (
	"strings"
	"testing"
)

func TestNoActivateCandidate(t *testing.T) {
	ok := WinInfo{Visible: true, Class: "Chrome_WidgetWin_1"}
	if !NoActivateCandidate(ok) {
		t.Fatal("a visible popup window with an empty title should get the style too")
	}
	for name, w := range map[string]WinInfo{
		"not visible":   {Class: "Chrome_WidgetWin_1"},
		"another class": {Visible: true, Class: "Notepad"},
		"tool window":   {Visible: true, Class: "Chrome_WidgetWin_1", ExStyle: WSExToolWindow},
	} {
		if NoActivateCandidate(w) {
			t.Fatalf("%s: should not get the style", name)
		}
	}
}

func TestJudgeForeground(t *testing.T) {
	none := FgSource{Down: MouseClick{AgoMS: -1}, Up: MouseClick{AgoMS: -1}}
	if JudgeForeground(1, 1, none) != ForegroundReal {
		t.Fatal("the foreground is this window and there was no user click: should be program activation")
	}
	if JudgeForeground(1, 2, none) != ForegroundTransient {
		t.Fatal("the foreground is no longer this window: should be transient")
	}
	click := func(root uintptr, class, exe string, ago int64, injected bool) MouseClick {
		return MouseClick{AgoMS: ago, Root: root, Class: class, Exe: exe, Injected: injected}
	}
	with := func(down, up MouseClick) FgSource {
		s := none
		s.Down, s.Up = down, up
		return s
	}
	noClick := MouseClick{AgoMS: -1}
	// The user clicked the instance window itself (also when the button was released before the event arrived): the
	// position recorded by the hook makes it a user click
	if JudgeForeground(1, 1, with(click(1, "Chrome_WidgetWin_1", "chrome.exe", 80, false), click(1, "Chrome_WidgetWin_1", "chrome.exe", 10, false))) != ForegroundUserClick {
		t.Fatal("a click just made on the window should count as a user click")
	}
	// Click on a taskbar button (taskbar of a secondary / the primary monitor) or a thumbnail: press or release lands
	// on the taskbar of explorer.exe
	for _, c := range []string{"Shell_SecondaryTrayWnd", "Shell_TrayWnd", "TaskListThumbnailWnd", "XamlExplorerHostIslandWindow"} {
		if JudgeForeground(1, 1, with(click(7, c, "explorer.exe", 300, false), click(7, c, "Explorer.EXE", 120, false))) != ForegroundUserTaskbar {
			t.Errorf("switching to the instance window by clicking %s should count as the user via the taskbar", c)
		}
	}
	// The thumbnail is already hidden at the release: the press on the thumbnail alone is enough
	if JudgeForeground(1, 1, with(click(7, "TaskListThumbnailWnd", "explorer.exe", 400, false), click(9, "Chrome_WidgetWin_1", "chrome.exe", 50, false))) != ForegroundUserTaskbar {
		t.Error("a press on the thumbnail should count as the user via the taskbar")
	}
	// Programs taking the foreground must not slip through
	for name, src := range map[string]FgSource{
		"no mouse record":             none,
		"injected click":              with(click(7, "Shell_SecondaryTrayWnd", "explorer.exe", 50, true), click(7, "Shell_SecondaryTrayWnd", "explorer.exe", 20, true)),
		"on the window, but injected": with(click(1, "Chrome_WidgetWin_1", "chrome.exe", 50, true), noClick),
		"taskbar click too long ago":  with(click(7, "Shell_TrayWnd", "explorer.exe", UserClickMS+1, false), click(7, "Shell_TrayWnd", "explorer.exe", UserClickMS+1, false)),
		"click on another window":     with(click(5, "Chrome_WidgetWin_1", "Code.exe", 50, false), click(5, "Chrome_WidgetWin_1", "Code.exe", 20, false)),
		"File Explorer window":        with(click(7, "CabinetWClass", "explorer.exe", 50, false), noClick),
		"previous foreground is the taskbar, but it was not clicked": {Prev: 7, PrevClass: "Shell_TrayWnd", PrevExe: "explorer.exe", InputAgoMS: 50, Down: noClick, Up: noClick},
	} {
		if v := JudgeForeground(1, 1, src); v != ForegroundReal {
			t.Errorf("%s: should still be treated as program activation, got %v", name, v)
		}
	}
	// Back from a dialog of serve, whose windows are not recorded as the previous foreground
	if v := JudgeForeground(1, 1, FgSource{Prev: 1, Down: noClick, Up: noClick}); v != ForegroundReturned {
		t.Errorf("back to the window that was the foreground before: %v", v)
	}
	// Still transient when the foreground is no longer this window (a taskbar click does not change that)
	if JudgeForeground(1, 2, with(click(7, "Shell_TrayWnd", "explorer.exe", 50, false), noClick)) != ForegroundTransient {
		t.Fatal("still transient when the foreground is no longer this window")
	}
	// Alt+Tab / Task View: the previous foreground is a switcher window of explorer.exe and there was keyboard or
	// mouse input just before
	alt := FgSource{Prev: 7, PrevClass: "XamlExplorerHostIslandWindow", PrevExe: "explorer.exe", InputAgoMS: 120, Down: noClick, Up: noClick}
	if JudgeForeground(1, 1, alt) != ForegroundUserShell {
		t.Fatal("switching to the instance window with Alt+Tab should count as a user action")
	}
	for _, c := range []string{"MultitaskingViewFrame", "TaskSwitcherWnd", "ForegroundStaging"} {
		src := alt
		src.PrevClass = c
		if !ShellSwitch(src) {
			t.Errorf("%s should count as a keyboard switch", c)
		}
	}
	for name, src := range map[string]FgSource{
		"no input for a long time": {Prev: 7, PrevClass: "MultitaskingViewFrame", PrevExe: "explorer.exe", InputAgoMS: ShellSwitchInputMS + 1},
		"input time unavailable":   {Prev: 7, PrevClass: "MultitaskingViewFrame", PrevExe: "explorer.exe", InputAgoMS: -1},
		// Only moving the mouse in Task View: GetLastInputInfo records the mouse move, the user has not chosen
		// anything
		"mouse only moved": {Prev: 7, PrevClass: "MultitaskingViewFrame", PrevExe: "explorer.exe", InputAgoMS: 0, InputMouse: true, Down: noClick, Up: noClick},
		"injected click": {Prev: 7, PrevClass: "MultitaskingViewFrame", PrevExe: "explorer.exe", InputAgoMS: 30, InputMouse: true,
			Down: MouseClick{AgoMS: 80, Down: true, Root: 7, Class: "MultitaskingViewFrame", Exe: "explorer.exe", Injected: true}, Up: noClick},
		"click on another window": {Prev: 7, PrevClass: "MultitaskingViewFrame", PrevExe: "explorer.exe", InputAgoMS: 30, InputMouse: true,
			Down: MouseClick{AgoMS: 80, Down: true, Root: 5, Class: "Chrome_WidgetWin_1", Exe: "Code.exe"}, Up: noClick},
	} {
		if ShellSwitch(src) {
			t.Errorf("%s: should not count as a user switch", name)
		}
	}
	// Clicked a thumbnail in Task View with the mouse: the last input is the mouse, but there is a non-injected click
	// on the switcher
	pick := FgSource{Prev: 7, PrevClass: "MultitaskingViewFrame", PrevExe: "explorer.exe", InputAgoMS: 40, InputMouse: true,
		Down: MouseClick{AgoMS: 120, Down: true, Root: 7, Class: "MultitaskingViewFrame", Exe: "explorer.exe"}, Up: MouseClick{AgoMS: 40, Root: 7, Class: "MultitaskingViewFrame", Exe: "explorer.exe"}}
	if !ShellSwitch(pick) {
		t.Error("clicking a thumbnail in Task View should count as a user switch")
	}
	if s := pick.String(); !strings.Contains(s, "last input 40 ms earlier (mouse)") {
		t.Errorf("the description should say that the last input was the mouse: %s", s)
	}
	if s := alt.String(); s != "previous foreground 0x7 (XamlExplorerHostIslandWindow, explorer.exe), last input 120 ms earlier" {
		t.Errorf("description: %s", s)
	}
	if s := with(click(7, "Shell_SecondaryTrayWnd", "explorer.exe", 300, false), click(7, "Shell_SecondaryTrayWnd", "explorer.exe", 120, true)).String(); s !=
		"previous foreground unknown, last input 0 ms earlier, last mouse press: 0x7 (Shell_SecondaryTrayWnd, explorer.exe) 300 ms earlier, release: 0x7 (Shell_SecondaryTrayWnd, explorer.exe) 120 ms earlier, injected" {
		t.Errorf("description: %s", s)
	}
	if s := (FgSource{InputAgoMS: -1, Down: noClick, Up: noClick}).String(); s != "previous foreground unknown, time of the last input unavailable" {
		t.Errorf("description: %s", s)
	}
}
