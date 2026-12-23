package mac

/*
#include <stdlib.h>
#include "ui_darwin.h"
*/
import "C"

import (
	"errors"
	"strings"
	"sync"
	"unsafe"
)

// OpKind is the kind of a drawing operation.
type OpKind int

const (
	OpFill   OpKind = C.WG_FILL   // filled rounded rectangle
	OpStroke OpKind = C.WG_STROKE // line inside the edge of a rounded rectangle
	OpCircle OpKind = C.WG_CIRCLE
	OpText   OpKind = C.WG_TEXT // one line, vertically centered
	OpIcon   OpKind = C.WG_ICON // icon of the program
)

// PanelRadius is the corner radius of the panels.
const PanelRadius = C.WG_PANEL_RADIUS

// Op is one drawing operation of a panel (points, origin at the top left).
type Op struct {
	Kind                      OpKind
	X, Y, W, H, Radius, Width float64
	R, G, B, A                uint8
	Text                      string
	FontSize                  float64
	FontWeight                int
	Align                     int // 0 left, 1 center, 2 right
}

// MenuItem is one line of the menu. Items of a submenu follow their parent with Depth one higher; an empty Label is a separator.
type MenuItem struct {
	Depth, ID        int
	Label            string
	Checked, Enabled bool
}

// UI holds the callbacks of the menu bar icon. They run on the main thread and must return quickly.
type UI struct {
	Hover   func()                      // the pointer arrived at the icon
	Panel   func() (ops []Op, w, h int) // content of the hover panel, asked for every second while it is shown
	Menu    func() []MenuItem           // asked for when the menu opens
	Command func(id int)                // a menu item was chosen
}

var (
	uiMu sync.Mutex
	ui   UI
)

func currentUI() UI {
	uiMu.Lock()
	defer uiMu.Unlock()
	return ui
}

// OpenUI adds the menu bar icon. ico is an .ico file, shown in the panel and in dialogs. It fails if RunLoop does not run (outside a desktop
// session).
func OpenUI(ico []byte, name string, u UI) error {
	if !C.wgLoopRunning() {
		return errors.New("no desktop session")
	}
	uiMu.Lock()
	ui = u
	uiMu.Unlock()
	p, n := C.CBytes(ico), C.CString(name)
	defer C.free(p)
	defer C.free(unsafe.Pointer(n))
	C.wg_ui_open(p, C.int(len(ico)), n)
	return nil
}

// CloseUI removes the icon and closes everything that is open. A dialog counts as canceled.
func CloseUI() { C.wg_ui_close() }

// withOps passes operations to C.
func withOps(ops []Op, f func(p *C.wg_op, n C.int)) {
	p := (*C.wg_op)(C.calloc(C.size_t(len(ops)+1), C.sizeof_wg_op))
	defer C.free(unsafe.Pointer(p))
	for i, o := range ops {
		c := C.wg_op{
			kind: C.int(o.Kind), x: C.double(o.X), y: C.double(o.Y), w: C.double(o.W), h: C.double(o.H), radius: C.double(o.Radius), width: C.double(o.Width),
			r: C.double(o.R) / 255, g: C.double(o.G) / 255, b: C.double(o.B) / 255, a: C.double(o.A) / 255,
			fontSize: C.double(o.FontSize), fontWeight: C.int(o.FontWeight), align: C.int(o.Align),
		}
		if o.Kind == OpText {
			c.text = C.CString(o.Text)
			defer C.free(unsafe.Pointer(c.text))
		}
		unsafe.Slice(p, len(ops))[i] = c
	}
	f(p, C.int(len(ops)))
}

//export wgUIHover
func wgUIHover() {
	if f := currentUI().Hover; f != nil {
		f()
	}
}

//export wgUIPanel
func wgUIPanel() {
	if f := currentUI().Panel; f != nil {
		ops, w, h := f()
		withOps(ops, func(p *C.wg_op, n C.int) { C.wg_panel_content(p, n, C.int(w), C.int(h)) })
	}
}

//export wgUIMenu
func wgUIMenu() {
	f := currentUI().Menu
	if f == nil {
		return
	}
	for _, it := range f() {
		s := C.CString(it.Label)
		C.wg_menu_add(C.int(it.Depth), C.int(it.ID), s, C.bool(it.Checked), C.bool(it.Enabled))
		C.free(unsafe.Pointer(s))
	}
}

//export wgUICommand
func wgUICommand(id C.int) {
	if f := currentUI().Command; f != nil {
		f(int(id))
	}
}

// TextWidth measures one line of text in the system font (points, rounded up).
func TextWidth(size float64, weight int, s string) int {
	c := C.CString(s)
	defer C.free(unsafe.Pointer(c))
	return int(C.wg_text_width(C.double(size), C.int(weight), c))
}

// Dark reports whether the dark appearance is in use.
func Dark() bool { return bool(C.wg_dark()) }

// OpenPanel shows the hover panel until HidePanel is called.
func OpenPanel() { C.wg_panel_open(true) }

// HidePanel hides the hover panel.
func HidePanel() { C.wg_panel_hide() }

// ShowNotice shows a notice at the top right of the screen for a few seconds.
func ShowNotice(ops []Op, w, h int) {
	withOps(ops, func(p *C.wg_op, n C.int) { C.wg_notice_show(p, n, C.int(w), C.int(h)) })
}

// OpenMenu opens the menu as a click on the icon does, without waiting for it to close.
func OpenMenu() { C.wg_menu_open() }

// EndMenu closes the menu.
func EndMenu() { C.wg_menu_end() }

// Confirm shows a dialog, waits for the answer and reports whether the user chose ok. It must not be called on the main thread.
func Confirm(title, text string, details []string, ok, cancel string) bool {
	var c [5]*C.char
	for i, s := range []string{title, text, strings.Join(details, "\n"), ok, cancel} {
		c[i] = C.CString(s)
		defer C.free(unsafe.Pointer(c[i]))
	}
	return bool(C.wg_confirm(c[0], c[1], c[2], c[3], c[4]))
}
