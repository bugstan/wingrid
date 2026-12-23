//go:build cgo

package ui

// The menu bar icon of macOS. Resting the pointer on it shows the same panel as on Windows, a click opens the menu. internal/mac draws the
// operations of the layout and runs the menu and the dialog; coordinates are points, so the scale is always 1.

import (
	"strings"
	"sync"

	"github.com/bugstan/wingrid/internal/i18n"
	"github.com/bugstan/wingrid/internal/mac"
)

// Tray is a running menu bar icon.
type Tray struct {
	tip  string
	logf func(string, ...any)
	snap func() Snapshot
	act  Actions
	cmds map[int]Cmd // of the open menu; used on the main thread only
	open bool        // false without a desktop session
	once sync.Once
}

// RunWith adds the menu bar icon. icon is the content of an .ico file. snap is called on the main thread (every second while the panel is
// shown, once when the menu opens); it must return quickly and must not call Confirm / Close. The callbacks in act run in new goroutines.
// Without a desktop session there is no icon, notices are dropped and no dialog is ever confirmed.
func RunWith(icon []byte, snap func() Snapshot, act Actions, opt Options) (*Tray, error) {
	t := &Tray{tip: opt.Tip, logf: opt.Logf, snap: snap, act: act}
	err := mac.OpenUI(icon, opt.Tip, mac.UI{
		Hover: func() { t.snap() }, // starts a refresh, so that the panel or the menu opens with current data
		Panel: t.panel, Menu: t.menu, Command: t.command,
	})
	if t.open = err == nil; !t.open {
		t.logf("no menu bar icon: %v", err)
	}
	return t, nil
}

// textMeasure measures text in the system font.
type textMeasure struct{}

func (textMeasure) TextWidth(f FontKind, s string) int {
	return mac.TextWidth(FontSpec[f].Size, FontSpec[f].Weight, s)
}

// macOps converts drawing operations and puts the background before them.
func macOps(l Layout, p Palette) []mac.Op {
	kinds := map[OpKind]mac.OpKind{OpFill: mac.OpFill, OpStroke: mac.OpStroke, OpCircle: mac.OpCircle, OpText: mac.OpText, OpIcon: mac.OpIcon}
	ops := append([]Op{{Kind: OpFill, R: FRect{0, 0, float64(l.W), float64(l.H)}, Radius: mac.PanelRadius, Color: p.Bg}}, l.Ops...)
	out := make([]mac.Op, len(ops))
	for i, o := range ops {
		out[i] = mac.Op{
			Kind: kinds[o.Kind], X: o.R.X, Y: o.R.Y, W: o.R.W, H: o.R.H, Radius: o.Radius, Width: o.Width,
			R: o.Color.R, G: o.Color.G, B: o.Color.B, A: o.Color.A,
			Text: o.Text, FontSize: FontSpec[o.Font].Size, FontWeight: FontSpec[o.Font].Weight, Align: int(o.Align),
		}
	}
	return out
}

func (t *Tray) panel() ([]mac.Op, int, int) {
	s := t.snap()
	if s.Title == "" {
		s.Title = t.tip
	}
	p := panelPalette()
	l := BuildLayout(s, p, 1, textMeasure{})
	return macOps(l, p), l.W, l.H
}

// panelPalette has a translucent background: the material behind the panels alone lets so much through that text is hard to read.
func panelPalette() Palette {
	p := PaletteFor(mac.Dark(), true)
	p.Bg.A = 170
	return p
}

func (t *Tray) menu() []mac.MenuItem {
	items, cmds := BuildMenu(t.snap())
	t.cmds = cmds
	return flattenMenu(items, 0, nil)
}

// flattenMenu lists the items of the tree in order.
func flattenMenu(items []MenuItem, depth int, out []mac.MenuItem) []mac.MenuItem {
	for _, it := range items {
		m := mac.MenuItem{Depth: depth}
		if !it.Separator {
			m.ID, m.Checked, m.Enabled = it.ID, it.Checked, len(it.Sub) > 0 || it.ID != 0 && !it.Disabled
			m.Label = strings.ReplaceAll(it.Label, "&&", "&") // BuildMenu escapes for Windows
		}
		out = flattenMenu(it.Sub, depth+1, append(out, m))
	}
	return out
}

func (t *Tray) command(id int) {
	if c, ok := t.cmds[id]; ok {
		t.act.run(c)
	}
}

// Notify shows a notice for a few seconds. A program that is not an app bundle cannot use the notifications of the system.
func (t *Tray) Notify(title, text string) {
	if t.open {
		p := panelPalette()
		l := BuildNotice(title, text, p, 1, textMeasure{})
		mac.ShowNotice(macOps(l, p), l.W, l.H)
	}
}

// Confirm shows a dialog and reports whether the user chose okText. It may be called from any goroutine except the callbacks of snap.
func (t *Tray) Confirm(title, text string, details []string, okText string) bool {
	return t.open && mac.Confirm(title, text, details, okText, i18n.T("Cancel", "取消"))
}

// Close removes the icon and closes an open menu or dialog.
func (t *Tray) Close() {
	t.once.Do(func() {
		if t.open {
			mac.CloseUI()
		}
	})
}

// DebugPopup, DebugMenu and DebugEndMenu open and close the panel and the menu without the mouse (/debug/tray).
func (t *Tray) DebugPopup(show bool) {
	switch {
	case !t.open:
	case show:
		mac.OpenPanel()
	default:
		mac.HidePanel()
	}
}

func (t *Tray) DebugMenu() {
	if t.open {
		mac.OpenMenu()
	}
}

func (t *Tray) DebugEndMenu() {
	if t.open {
		mac.EndMenu()
	}
}
