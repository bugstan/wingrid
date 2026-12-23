package geom

import "testing"

// On macOS a slot holds a normal window (87 points of tab strip and toolbar, at least 500x375), and DeviceScale does not matter.
func TestSlotsInPoints(t *testing.T) {
	points = true
	defer func() { points = false; ViewportH = DefaultViewportH }()
	ViewportH = MacViewportH
	mons := []Monitor{{Device: "DISPLAY1", Primary: true, Bounds: Rect{W: 1920, H: 1080}, Work: Rect{Y: 30, W: 1920, H: 960}}}
	slots, _ := ComputeSlots(mons)
	if len(slots) != 3 || slots[0].Rect != (Rect{Y: 30, W: 637, H: 960}) || slots[0].Viewport != (Size{637, 873}) || slots[0].Logical != (Size{637, 960}) {
		t.Errorf("1920x1080: %+v", slots)
	}
	mons[0].Work = Rect{Y: 38, W: 1470, H: 780}
	if slots, _ := ComputeSlots(mons); len(slots) != 0 {
		t.Errorf("780 points are too low for a viewport of 700: %+v", slots)
	}
}
