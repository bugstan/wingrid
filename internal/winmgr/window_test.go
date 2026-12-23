package winmgr

import (
	"testing"

	"github.com/bugstan/wingrid/internal/geom"
)

func TestEligible(t *testing.T) {
	base := WinInfo{Visible: true, Title: "x", Class: "Chrome_WidgetWin_1", Frame: geom.Rect{W: 10, H: 10}}
	if !Eligible(base) {
		t.Fatal("a normal window should count")
	}
	mod := func(f func(*WinInfo)) WinInfo { w := base; f(&w); return w }
	for name, w := range map[string]WinInfo{
		"invisible":             mod(func(w *WinInfo) { w.Visible = false }),
		"minimized":             mod(func(w *WinInfo) { w.Iconic = true }),
		"cloaked":               mod(func(w *WinInfo) { w.Cloaked = true }),
		"tool window":           mod(func(w *WinInfo) { w.ExStyle = wsExToolWindow }),
		"no title":              mod(func(w *WinInfo) { w.Title = "" }),
		"desktop":               mod(func(w *WinInfo) { w.Class = "Progman" }),
		"taskbar":               mod(func(w *WinInfo) { w.Class = "Shell_SecondaryTrayWnd" }),
		"click-through overlay": mod(func(w *WinInfo) { w.ExStyle = wsExLayered | wsExTransparent }),
		"zero size":             mod(func(w *WinInfo) { w.Frame = geom.Rect{} }),
	} {
		if Eligible(w) {
			t.Errorf("%s should not count as occupying", name)
		}
	}
}
