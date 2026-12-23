package winmgr

import "github.com/bugstan/wingrid/internal/geom"

// Tracked is the information about an instance that serve gives to the Tracker.
type Tracked struct {
	PID    uint32
	HWND   uintptr // if 0, the Tracker looks it up by PID
	Slot   int
	Placed *geom.Rect // visible frame read back at the last placement
	Hold   bool
	Peek   bool
}

// Callbacks are the Tracker's callbacks (all called on the Tracker thread; implementations must be safe for
// concurrent use).
type Callbacks struct {
	OnEvent      func(port int, kind string, rect *geom.Rect)
	OnRestored   func(port, slot int, frame geom.Rect, hwnd uintptr)
	OnForeground func(port int, hwnd uintptr, src FgSource)
	OnHwnd       func(port int, hwnd uintptr) // main window found / changed
	// SlotRect returns the current rectangle of a slot (it changes with the monitors); PickSlot picks a slot for a
	// restore (prefer is the previous slot, own are the instance's own windows).
	SlotRect func(slot int) (geom.Rect, bool)
	PickSlot func(prefer int, own map[uintptr]bool) (geom.Slot, error)
	Logf     func(string, ...any)
}
