package winmgr

// Browser windows over CDP: how wingrid lists and moves the windows of its instances on macOS, where moving a window of another process
// with system calls needs the accessibility permission. Platform independent, so that it can be tested anywhere.

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/i18n"
)

// Caller sends CDP commands to a browser (cdpproxy.Session).
type Caller interface {
	Call(method string, params, out any) error
}

// Window states of CDP.
const (
	stateNormal     = "normal"
	stateMinimized  = "minimized"
	stateFullscreen = "fullscreen"
)

// browserWindow is a window of an instance as CDP describes it.
type browserWindow struct {
	ID       int
	State    string
	Frame    geom.Rect
	DevTools bool // undocked developer tools: all its pages are devtools://
}

// cdpBounds is Browser.Bounds.
type cdpBounds struct {
	Left   int    `json:"left"`
	Top    int    `json:"top"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	State  string `json:"windowState"`
}

func (b cdpBounds) rect() geom.Rect { return geom.Rect{X: b.Left, Y: b.Top, W: b.Width, H: b.Height} }

// cdpTimeout limits one command: placing a window holds the layout lock, and a browser that hangs must not block the other instances.
var cdpTimeout = 5 * time.Second

func cdpCall(c Caller, method string, params, out any) error {
	type result struct {
		raw json.RawMessage
		err error
	}
	done := make(chan result, 1)
	go func() {
		var r result
		r.err = c.Call(method, params, &r.raw)
		done <- r
	}()
	select {
	case r := <-done:
		if r.err != nil || out == nil {
			return r.err
		}
		return json.Unmarshal(r.raw, out)
	case <-time.After(cdpTimeout):
		return errors.New(method + i18n.T(": the browser does not answer", "：浏览器没有应答"))
	}
}

// readBrowserWindows lists the windows of the browser, in the order of their first page.
func readBrowserWindows(c Caller) ([]browserWindow, error) {
	var ts struct {
		TargetInfos []struct {
			TargetID string `json:"targetId"`
			Type     string `json:"type"`
			URL      string `json:"url"`
		} `json:"targetInfos"`
	}
	if err := cdpCall(c, "Target.getTargets", nil, &ts); err != nil {
		return nil, err
	}
	var out []browserWindow
	index := map[int]int{}
	for _, t := range ts.TargetInfos {
		if t.Type != "page" {
			continue
		}
		var w struct {
			WindowID int       `json:"windowId"`
			Bounds   cdpBounds `json:"bounds"`
		}
		if err := cdpCall(c, "Browser.getWindowForTarget", map[string]any{"targetId": t.TargetID}, &w); err != nil {
			continue // the page was closed in the meantime, or it has no window
		}
		dev := strings.HasPrefix(t.URL, "devtools://")
		if i, ok := index[w.WindowID]; ok {
			out[i].DevTools = out[i].DevTools && dev
			continue
		}
		index[w.WindowID] = len(out)
		out = append(out, browserWindow{ID: w.WindowID, State: w.Bounds.State, Frame: w.Bounds.rect(), DevTools: dev})
	}
	return out, nil
}

func browserBounds(c Caller, id int) (cdpBounds, error) {
	var r struct {
		Bounds cdpBounds `json:"bounds"`
	}
	err := cdpCall(c, "Browser.getWindowBounds", map[string]any{"windowId": id}, &r)
	return r.Bounds, err
}

// moveBrowserWindow puts a window on the target rectangle, restoring it first if it is minimized, maximized or full screen, and returns the
// frame read back. The frame differs when the target is smaller than the minimum size of the window.
func moveBrowserWindow(c Caller, id int, target geom.Rect) (geom.Rect, error) {
	set := func(b map[string]any) error {
		return cdpCall(c, "Browser.setWindowBounds", map[string]any{"windowId": id, "bounds": b}, nil)
	}
	b, err := browserBounds(c, id)
	if err != nil {
		return geom.Rect{}, err
	}
	if b.State == stateMinimized || b.State == stateFullscreen || b.State != stateNormal && b.rect() != target {
		if err := set(map[string]any{"windowState": stateNormal}); err != nil {
			return b.rect(), err
		}
		// Leaving full screen is animated
		for range 30 {
			if b, err = browserBounds(c, id); err != nil {
				return geom.Rect{}, err
			}
			if b.State != stateMinimized && b.State != stateFullscreen {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	if b.rect() == target {
		return target, nil
	}
	if err := set(map[string]any{"left": target.X, "top": target.Y, "width": target.W, "height": target.H}); err != nil {
		return b.rect(), err
	}
	for range 5 {
		if b, err = browserBounds(c, id); err != nil {
			return geom.Rect{}, err
		}
		if b.rect() == target {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	return b.rect(), nil
}
