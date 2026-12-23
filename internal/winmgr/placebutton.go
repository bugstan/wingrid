package winmgr

import (
	"fmt"

	"github.com/bugstan/wingrid/internal/geom"
)

// ButtonRefresh records a re-registration of the taskbar button; it exists only when the window was on different
// monitors before and after the placement. String is for the log.
type ButtonRefresh struct {
	From geom.Rect // window frame before the placement
	Err  error     // why the re-registration failed
}

func (b *ButtonRefresh) String() string {
	if b.Err != nil {
		return fmt.Sprintf("window moved from %v to another monitor, re-registering the taskbar button failed: %v", b.From, b.Err)
	}
	return fmt.Sprintf("window moved from %v to another monitor, taskbar button re-registered", b.From)
}

// placeKeepingButton places the window and re-registers the taskbar button when the window was on different monitors
// (the primary monitor if it intersects none) before and after. Explorer moves a button only when the window's
// "nearest monitor" changes; when the window was off screen or the button was registered on another monitor anyway,
// moving it into a slot does not move the button, see taskbar_windows.go.
func placeKeepingButton(h uintptr, target geom.Rect, monitor func(uintptr) uintptr, frame func(uintptr) geom.Rect,
	move func(uintptr, geom.Rect) geom.Rect, refresh func(uintptr) error) (geom.Rect, *ButtonRefresh) {
	before, from := monitor(h), frame(h)
	fr := move(h, target)
	if monitor(h) == before {
		return fr, nil
	}
	return fr, &ButtonRefresh{From: from, Err: refresh(h)}
}
