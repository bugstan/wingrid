package winmgr

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/bugstan/wingrid/internal/geom"
)

// fakeBrowser is a browser with one window per entry of wins; every target belongs to a window.
type fakeBrowser struct {
	targets []map[string]string
	window  map[string]int
	wins    map[int]*cdpBounds
	minW    int
	calls   []string
}

func (f *fakeBrowser) Call(method string, params, out any) error {
	f.calls = append(f.calls, method)
	b, _ := json.Marshal(params)
	var p struct {
		TargetID string
		WindowID int
		Bounds   struct {
			Left, Top, Width, Height *int
			WindowState              string
		}
	}
	_ = json.Unmarshal(b, &p)
	var r any = map[string]any{}
	switch method {
	case "Target.getTargets":
		r = map[string]any{"targetInfos": f.targets}
	case "Browser.getWindowForTarget":
		id, ok := f.window[p.TargetID]
		if !ok {
			return errors.New("no window")
		}
		r = map[string]any{"windowId": id, "bounds": f.wins[id]}
	case "Browser.getWindowBounds":
		r = map[string]any{"bounds": f.wins[p.WindowID]}
	case "Browser.setWindowBounds":
		w := f.wins[p.WindowID]
		switch {
		case p.Bounds.WindowState != "":
			w.State = p.Bounds.WindowState
		case w.State != stateNormal:
			return errors.New("restore it to normal state first")
		default:
			w.Left, w.Top, w.Width, w.Height = *p.Bounds.Left, *p.Bounds.Top, max(*p.Bounds.Width, f.minW), *p.Bounds.Height
		}
	}
	b, _ = json.Marshal(r)
	return json.Unmarshal(b, out)
}

func TestReadBrowserWindows(t *testing.T) {
	f := &fakeBrowser{
		targets: []map[string]string{
			{"targetId": "a", "type": "page", "url": "about:blank"}, {"targetId": "w", "type": "service_worker"}, {"targetId": "gone", "type": "page"},
			{"targetId": "b", "type": "page", "url": "https://x/"}, {"targetId": "d", "type": "page", "url": "devtools://devtools/x"}},
		window: map[string]int{"a": 1, "b": 1, "d": 2},
		wins:   map[int]*cdpBounds{1: {1, 2, 3, 4, stateNormal}, 2: {5, 6, 7, 8, stateMinimized}},
	}
	got, err := readBrowserWindows(f)
	want := []browserWindow{{ID: 1, State: stateNormal, Frame: geom.Rect{X: 1, Y: 2, W: 3, H: 4}}, {ID: 2, State: stateMinimized, Frame: geom.Rect{X: 5, Y: 6, W: 7, H: 8}, DevTools: true}}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestMoveBrowserWindow(t *testing.T) {
	target := geom.Rect{X: 10, Y: 30, W: 600, H: 800}
	for _, state := range []string{stateNormal, stateMinimized, "maximized", stateFullscreen} {
		f := &fakeBrowser{wins: map[int]*cdpBounds{1: {0, 0, 500, 500, state}}}
		if fr, err := moveBrowserWindow(f, 1, target); err != nil || fr != target || f.wins[1].State != stateNormal {
			t.Errorf("%s: %v, %v, state %s", state, fr, err, f.wins[1].State)
		}
	}
	// A minimized or full screen window keeps the bounds it had before; it must be restored all the same
	for _, state := range []string{stateMinimized, stateFullscreen} {
		f := &fakeBrowser{wins: map[int]*cdpBounds{1: {10, 30, 600, 800, state}}}
		if fr, err := moveBrowserWindow(f, 1, target); err != nil || fr != target || f.wins[1].State != stateNormal {
			t.Errorf("%s with the target bounds: %v, %v, state %s", state, fr, err, f.wins[1].State)
		}
	}
	// A window that fills the work area counts as maximized; it is in place and must not be touched
	f := &fakeBrowser{wins: map[int]*cdpBounds{1: {10, 30, 600, 800, "maximized"}}}
	if fr, err := moveBrowserWindow(f, 1, target); err != nil || fr != target || slices.Contains(f.calls, "Browser.setWindowBounds") {
		t.Errorf("window in place: %v, %v, calls %v", fr, err, f.calls)
	}
	// The minimum size is read back
	f = &fakeBrowser{minW: 700, wins: map[int]*cdpBounds{1: {0, 0, 900, 500, stateNormal}}}
	if fr, err := moveBrowserWindow(f, 1, target); err != nil || fr.W != 700 {
		t.Errorf("minimum width: %v, %v", fr, err)
	}
}

type hangingBrowser struct{}

func (hangingBrowser) Call(string, any, any) error { select {} }

func TestCdpCallTimeout(t *testing.T) {
	defer func(d time.Duration) { cdpTimeout = d }(cdpTimeout)
	cdpTimeout = 20 * time.Millisecond
	if _, err := readBrowserWindows(hangingBrowser{}); err == nil {
		t.Error("a browser that hangs should give an error")
	}
}
