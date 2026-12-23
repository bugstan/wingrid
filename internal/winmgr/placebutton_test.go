package winmgr

import (
	"errors"
	"testing"

	"github.com/bugstan/wingrid/internal/geom"
)

// The button is re-registered only when the monitor differs before and after the placement, not for a move within one
// monitor.
func TestPlaceKeepingButton(t *testing.T) {
	left, right := geom.Rect{X: -1440, W: 1440, H: 2560}, geom.Rect{X: 2560, W: 2560, H: 1600}
	monOf := func(r geom.Rect) uintptr { // the monitor it intersects; the primary monitor (1) if none
		switch {
		case geom.Intersect(r, left).Area() > 0:
			return 2
		case geom.Intersect(r, right).Area() > 0:
			return 3
		}
		return 1
	}
	cases := []struct {
		name       string
		from, to   geom.Rect
		refreshErr error
		want       bool
	}{
		{"move within one monitor", geom.Rect{X: 2560, W: 640, H: 1552}, geom.Rect{X: 3200, W: 640, H: 1552}, nil, false},
		{"move to another monitor", geom.Rect{X: 2560, W: 640, H: 1552}, geom.Rect{X: -1440, Y: 0, W: 720, H: 1256}, nil, true},
		{"from off screen into a slot", geom.Rect{X: 5334, W: 641, H: 1553}, geom.Rect{X: 4480, W: 640, H: 1552}, nil, true},
		{"from the primary to a secondary monitor, registration fails", geom.Rect{X: 100, W: 640, H: 1552}, geom.Rect{X: 2560, W: 640, H: 1552}, errors.New("timeout"), true},
	}
	for _, c := range cases {
		cur, refreshed := c.from, 0
		fr, br := placeKeepingButton(7, c.to,
			func(uintptr) uintptr { return monOf(cur) },
			func(uintptr) geom.Rect { return cur },
			func(_ uintptr, r geom.Rect) geom.Rect { cur = r; return r },
			func(h uintptr) error {
				if h != 7 || cur != c.to {
					t.Errorf("%s: window %d at %v during the registration, should already be placed at %v", c.name, h, cur, c.to)
				}
				refreshed++
				return c.refreshErr
			})
		if fr != c.to {
			t.Errorf("%s: returned %v", c.name, fr)
		}
		if got := br != nil; got != c.want || refreshed != map[bool]int{true: 1}[c.want] {
			t.Errorf("%s: re-registered %v (%d calls), want %v", c.name, got, refreshed, c.want)
			continue
		}
		if br != nil && (br.From != c.from || !errors.Is(br.Err, c.refreshErr)) {
			t.Errorf("%s: %+v", c.name, br)
		}
	}
}
