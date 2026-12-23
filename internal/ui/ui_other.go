//go:build !windows

package ui

// Stubs for unsupported systems, so that the rest of the code compiles and the pure logic can be tested. The methods here are
// what a port to a new system has to implement.

import (
	"runtime"

	"github.com/bugstan/wingrid/internal/i18n"
)

// Tray is a running tray UI.
type Tray struct{}

var errUnsupported = i18n.Error("the tray UI does not support this system", "托盘界面不支持这个系统")

// RunWith starts the tray. macOS has no user interface yet: serve runs without one there, notifications are only logged and no dialog is
// ever confirmed.
func RunWith(icon []byte, snap func() Snapshot, act Actions, opt Options) (*Tray, error) {
	if runtime.GOOS == "darwin" {
		return &Tray{}, nil
	}
	return nil, errUnsupported
}

// Notify shows a system notification.
func (t *Tray) Notify(title, text string) {}

// Confirm shows a confirmation dialog and reports whether the user confirmed.
func (t *Tray) Confirm(title, text string, details []string, okText string) bool { return false }

// Close closes the tray.
func (t *Tray) Close() {}

// DebugPopup, DebugMenu and DebugEndMenu open and close the popup panel and the menu in tests.
func (t *Tray) DebugPopup(show bool) {}
func (t *Tray) DebugMenu()           {}
func (t *Tray) DebugEndMenu()        {}
