//go:build !windows && !(darwin && cgo)

package winmgr

// Stubs for unsupported platforms, so that the rest of the code compiles and the pure logic can be tested. To support
// a new platform, implement the functions listed here in *_<platform>.go and exclude that platform from the build
// constraint above.

import (
	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/i18n"
)

var errUnsupported = i18n.Error("window management is not supported on this system", "窗口管理不支持这个系统")

// InitDPI makes this process use physical pixels as coordinates.
func InitDPI() {}

// ListMonitors enumerates the monitors (physical pixels).
func ListMonitors() ([]geom.Monitor, error) { return nil, errUnsupported }

// ListWindows enumerates all top-level windows in Z order (top to bottom).
func ListWindows() []Window { return nil }

// IsChromeWindow reports whether it is a top-level Chrome browser window.
func IsChromeWindow(w Window) bool { return false }

// ListProcs enumerates processes; Chrome processes come with their command line arguments.
func ListProcs() (map[uint32]*Proc, error) { return nil, errUnsupported }

// ProcessCreated returns the creation time of the process; an error if it does not exist or has exited.
func ProcessCreated(pid uint32) (int64, error) { return 0, errUnsupported }

// ParentPID returns the PID of the parent process.
func ParentPID(pid uint32) (uint32, error) { return 0, errUnsupported }

// Foreground returns the foreground window.
func Foreground() uintptr { return 0 }

// MarkForeground notes the foreground window before an instance window is placed or started, for RestoreForeground.
func MarkForeground() FgMark { return FgMark{} }

// RestoreForeground gives the foreground back if the instances pids took it, and reports whether the foreground is
// now not a stolen one.
func RestoreForeground(mark FgMark, pids []uint32) bool { return true }

// Activate restores the window and makes it the foreground.
func Activate(h uintptr) {}

// RaiseNoActivate raises the window above ordinary windows without activating it.
func RaiseNoActivate(h uintptr) {}

// SetNoActivate sets / clears the window's "do not activate" flag and reports whether anything changed.
func SetNoActivate(h uintptr, on bool) bool { return false }

// PostClose asks the window to close (same as clicking the close button).
func PostClose(h uintptr) {}

// PlaceWindow puts the window's visible frame on the target rectangle without activating it and returns the visible
// frame read back.
func PlaceWindow(h uintptr, target geom.Rect) (geom.Rect, *ButtonRefresh) { return geom.Rect{}, nil }

// PlaceMain places the instance's main window into slot and returns the visible frame read back.
func PlaceMain(h uintptr, slot geom.Rect) (geom.Rect, *ButtonRefresh) { return geom.Rect{}, nil }

// Tracker tracks instance windows: it records window events, restores windows that left their slot, and watches
// foreground changes.
type Tracker struct{}

// StartTracker starts window tracking.
func StartTracker(cb Callbacks) (*Tracker, error) { return nil, errUnsupported }

// Set registers or updates an instance.
func (t *Tracker) Set(port int, info Tracked) {}

// RemoveIf stops tracking only if the port still tracks pid.
func (t *Tracker) RemoveIf(port int, pid uint32) {}

// Close stops tracking.
func (t *Tracker) Close() {}
