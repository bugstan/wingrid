package winmgr

// Platform-independent window and process types, and lookup logic that depends only on each platform's enumeration
// functions. The functions each platform must implement are listed in winmgr_other.go (stubs for unsupported
// platforms).

import (
	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/i18n"
	"github.com/bugstan/wingrid/internal/instance"
)

// Window is a top-level window.
type Window struct {
	HWND    uintptr
	PID     uint32
	WinInfo           // visibility, styles, title, class name, visible frame (Frame)
	Rect    geom.Rect // GetWindowRect (including the invisible resize borders)
	Zoomed  bool
}

// FindMainWindow finds the top-level browser window of the PID, preferring one that is not minimized.
func FindMainWindow(pid uint32) uintptr {
	var first uintptr
	for _, w := range ListWindows() {
		if w.PID == pid && IsChromeWindow(w) {
			if !w.Iconic {
				return w.HWND
			}
			if first == 0 {
				first = w.HWND
			}
		}
	}
	return first
}

// Proc is a process: PID, parent process, executable name and, where readable (chrome.exe), the command line.
type Proc struct {
	PID    uint32
	Parent uint32
	Exe    string
	Args   instance.Args
}

// ProcessAlive checks by PID + creation time that the process still exists (guards against PID reuse).
func ProcessAlive(pid uint32, created int64) bool {
	c, err := ProcessCreated(pid)
	return err == nil && c == created
}

// ProcChain lists the chain of parent processes; it stops when a parent has exited or its PID was reused (created
// later than the child).
func ProcChain(pid uint32) []ChainEntry {
	procs, _ := ListProcs()
	var out []ChainEntry
	child := int64(1 << 62)
	for range 12 {
		e := ChainEntry{PID: pid}
		if p := procs[pid]; p != nil {
			e.Process = p.Exe
		}
		c, err := ProcessCreated(pid)
		if err != nil || c > child {
			out = append(out, e)
			break
		}
		e.Alive, e.Created = true, c
		out = append(out, e)
		pp, err := ParentPID(pid)
		if err != nil || pp == 0 || pp == pid {
			break
		}
		pid, child = pp, c
	}
	return out
}

// WinInfo holds the properties that decide whether a window counts as occupying a slot.
type WinInfo struct {
	Visible, Iconic, Cloaked bool
	ExStyle                  uint32
	Title, Class             string
	Frame                    geom.Rect
}

// WSExToolWindow is the tool window style (floating toolbars, IME candidate lists and the like), which does not count as occupying.
const WSExToolWindow = wsExToolWindow

const (
	wsExToolWindow  = 0x00000080
	wsExTransparent = 0x00000020
	wsExLayered     = 0x00080000
)

// Class names of shell windows such as the desktop and the taskbar, which are not user windows.
var shellClasses = map[string]bool{
	"Progman": true, "WorkerW": true, "Shell_TrayWnd": true, "Shell_SecondaryTrayWnd": true,
}

// ExcludeReason returns why a window does not count as occupying slots, or an empty string if it does.
// Excluded: invisible, minimized, cloaked by DWM (other virtual desktops, suspended UWP apps), untitled, desktop and taskbar, tool windows
// (IME candidate lists, floating toolbars and the like), click-through overlays (full-screen transparent windows such as GPU overlays), zero size.
func ExcludeReason(w WinInfo) string {
	switch {
	case !w.Visible:
		return i18n.T("invisible", "不可见")
	case w.Iconic:
		return i18n.T("minimized", "最小化")
	case w.Cloaked:
		return "cloaked"
	case w.Title == "":
		return i18n.T("no title", "无标题")
	case shellClasses[w.Class]:
		return i18n.T("desktop or taskbar", "桌面 / 任务栏")
	case w.ExStyle&wsExToolWindow != 0:
		return i18n.T("tool window", "工具窗口")
	case w.ExStyle&wsExLayered != 0 && w.ExStyle&wsExTransparent != 0:
		return i18n.T("click-through overlay", "穿透叠加层")
	case w.Frame.W <= 0 || w.Frame.H <= 0:
		return i18n.T("zero size", "零尺寸")
	}
	return ""
}

// Eligible reports whether a window counts as occupying slots (see ExcludeReason).
func Eligible(w WinInfo) bool { return ExcludeReason(w) == "" }
