package winmgr

import (
	"testing"

	"github.com/bugstan/wingrid/internal/geom"
)

func TestRestoreDecision(t *testing.T) {
	slot := geom.Rect{X: 0, Y: 0, W: 800, H: 1500}
	placed := geom.Rect{X: 1, Y: 0, W: 799, H: 1500}
	if Misplaced(Observe{Frame: slot}, slot, nil) || Misplaced(Observe{Frame: geom.Rect{X: 1, Y: 1, W: 799, H: 1499}}, slot, nil) {
		t.Error("on the slot (±1 pixel): should not be restored")
	}
	if Misplaced(Observe{Frame: geom.Rect{X: 5, Y: 0, W: 795, H: 1500}}, slot, &geom.Rect{X: 5, Y: 0, W: 795, H: 1500}) {
		t.Error("same position as read back at the last placement: should not be restored over and over")
	}
	_ = placed
	for name, o := range map[string]Observe{
		"minimized":  {Iconic: true, Frame: slot},
		"maximized":  {Zoomed: true, Frame: slot},
		"moved away": {Frame: geom.Rect{X: 900, Y: 0, W: 800, H: 1500}},
	} {
		if !Misplaced(o, slot, nil) {
			t.Errorf("%s: should be restored", name)
		}
	}
	if ShouldRestore(10000, 8001, false, true) {
		t.Error("less than 2 seconds: should not be restored")
	}
	if !ShouldRestore(10000, 8000, false, true) {
		t.Error("after 2 seconds: should be restored")
	}
	if ShouldRestore(10000, 0, true, true) {
		t.Error("should not be restored while held")
	}
}

// After placing or starting an instance window the foreground is given back only if our instance window took it; not
// if the user switched to another program meanwhile.
func TestForegroundStolen(t *testing.T) {
	const prev, inst, other = 0x10, 0x20, 0x30
	ours := func(h uintptr) bool { return h == inst }
	for _, c := range []struct {
		name      string
		prev, cur uintptr
		want      bool
	}{
		{"instance window took the foreground", prev, inst, true},
		{"foreground unchanged", prev, prev, false},
		{"user switched to another program meanwhile", prev, other, false},
		{"no foreground for the moment", prev, 0, false},
		{"foreground before the placement unknown", 0, inst, false},
		{"foreground before the placement was the instance window", inst, inst, false},
	} {
		if got := ForegroundStolen(c.prev, c.cur, ours); got != c.want {
			t.Errorf("%s: ForegroundStolen(0x%X, 0x%X) = %v, want %v", c.name, c.prev, c.cur, got, c.want)
		}
	}
}
