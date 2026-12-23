package ui

// Hover popup panel: WS_EX_NOACTIVATE | WS_EX_TOOLWINDOW | WS_EX_TOPMOST, shown with SW_SHOWNOACTIVATE, never takes the focus.
// Win11 look: DWM rounded corners and system backdrop material (acrylic).
// Drawing: canvas.go rasterizes shapes and icons in software into a premultiplied BGRA DIB; GDI draws the text into a mask DIB of
// the same size (Segoe UI Variable + Microsoft YaHei UI, anti-aliased), which is then composited by color. This keeps the alpha
// channel correct, so text does not turn transparent on the backdrop material. While shown, snap is called and the panel redrawn
// every second; the timers stop when it is hidden.

import (
	"fmt"
	"math"
	"unsafe"

	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/i18n"
)

type fontSet struct {
	h        [2]uintptr // 0 Western, 1 Chinese
	asc, dsc int32      // larger ascent / descent of the two fonts
}

type popup struct {
	t       *Tray
	hwnd    uintptr
	visible bool
	rect    geom.Rect

	scale float64
	fonts [fontCount]fontSet

	dc, bmp   uintptr // DIB for presenting (the canvas)
	bits      unsafe.Pointer
	mdc, mbmp uintptr // text mask DIB
	mbits     unsafe.Pointer
	old, mold uintptr // original bitmaps of the two DCs (selected back before the DIBs are deleted)
	w, h      int

	iconPix  []uint8
	iconSize int
}

func newPopup(t *Tray, inst uintptr) (*popup, error) {
	p := &popup{t: t}
	h, _, err := pCreateWindowExW.Call(wsExNoActivate|wsExToolWindow|wsExTopmost, uintptr(unsafe.Pointer(u16(popupClass))), uintptr(unsafe.Pointer(u16("wingrid"))),
		wsPopup, 0, 0, 1, 1, 0, 0, inst, 0)
	if h == 0 {
		return nil, fmt.Errorf(i18n.T("cannot create the popup panel: %v", "创建浮窗失败：%v"), err)
	}
	p.hwnd = h
	winMu.Lock()
	windows[h] = t
	winMu.Unlock()
	mdc, _, _ := pCreateCompatibleDC.Call(0) // created first because measuring for the layout needs it
	p.mdc = mdc

	corner := uint32(dwmwcpRound)
	pDwmSetWindowAttribute.Call(h, dwmwaWindowCornerPref, uintptr(unsafe.Pointer(&corner)), 4)
	m := margins{-1, -1, -1, -1}
	pDwmExtendFrameIntoClient.Call(h, uintptr(unsafe.Pointer(&m)))
	backdrop := uint32(dwmsbtTransientWindow)
	pDwmSetWindowAttribute.Call(h, dwmwaSystemBackdropType, uintptr(unsafe.Pointer(&backdrop)), 4)
	p.applyDark()
	return p, nil
}

// applyDark makes the DWM backdrop material and border follow light / dark.
func (p *popup) applyDark() {
	v := uint32(0)
	if p.t.dark {
		v = 1
	}
	pDwmSetWindowAttribute.Call(p.hwnd, dwmwaUseImmersiveDarkMode, uintptr(unsafe.Pointer(&v)), 4)
}

func (p *popup) proc(msg uint32, wp, lp uintptr) (uintptr, bool) {
	switch msg {
	case wmMouseActivate:
		return maNoActivate, true // clicking the panel does not activate it either
	case wmNCActivate:
		// The panel is never activated; handle the non-client area as if it were, so that the backdrop material looks active instead of
		// falling back to a solid color.
		r, _, _ := pDefWindowProcW.Call(p.hwnd, uintptr(msg), 1, lp)
		return r, true
	case wmEraseBkgnd:
		return 1, true
	case wmPaint:
		var ps paintStruct
		hdc, _, _ := pBeginPaint.Call(p.hwnd, uintptr(unsafe.Pointer(&ps)))
		if p.dc != 0 {
			pBitBlt.Call(hdc, 0, 0, uintptr(p.w), uintptr(p.h), p.dc, 0, 0, srcCopy)
		}
		pEndPaint.Call(p.hwnd, uintptr(unsafe.Pointer(&ps)))
		return 0, true
	case wmDpiChanged:
		return 0, true // we size the panel by the DPI of the target monitor and ignore the rectangle suggested by the system
	}
	return 0, false
}

// anchorRect is the icon rectangle, or the position from the callback if it is not available (such as an icon in the collapsed
// overflow area).
func (p *popup) anchorRect() geom.Rect {
	if r, ok := p.t.IconRect(); ok {
		return r
	}
	a := p.t.anchor
	if a.X == 0 && a.Y == 0 {
		pGetCursorPos.Call(uintptr(unsafe.Pointer(&a)))
	}
	return geom.Rect{X: int(a.X), Y: int(a.Y), W: 1, H: 1}
}

// show lays out the panel for the DPI of the icon's monitor and shows it (without activating); if already shown, it only refreshes.
func (p *popup) show() {
	if p.visible {
		p.refresh()
		return
	}
	p.visible = true
	p.refresh()
	pShowWindow.Call(p.hwnd, swShowNoActivate)
	pSendMessageW.Call(p.hwnd, wmNCActivate, 1, 0)
	pUpdateWindow.Call(p.hwnd)
	pSetTimer.Call(p.t.hwnd, timerFresh, 1000, 0)
	pSetTimer.Call(p.t.hwnd, timerHover, hoverMS, 0)
}

func (p *popup) hide() {
	if !p.visible {
		return
	}
	p.visible = false
	pKillTimer.Call(p.t.hwnd, timerFresh)
	pKillTimer.Call(p.t.hwnd, timerHover)
	pShowWindow.Call(p.hwnd, swHide)
}

// refresh takes a new snapshot, lays out, paints and places the window next to the icon.
func (p *popup) refresh() {
	if !p.visible {
		return
	}
	anchor := p.anchorRect()
	ar := rect{int32(anchor.X), int32(anchor.Y), int32(anchor.Right()), int32(anchor.Bottom())}
	hmon, _, _ := pMonitorFromRect.Call(uintptr(unsafe.Pointer(&ar)), monitorDefaultNearest)
	var mi monitorInfo
	mi.Size = uint32(unsafe.Sizeof(mi))
	pGetMonitorInfoW.Call(hmon, uintptr(unsafe.Pointer(&mi)))
	var dx, dy uint32 = 96, 96
	if hr, _, _ := pGetDpiForMonitor.Call(hmon, mdtEffectiveDpi, uintptr(unsafe.Pointer(&dx)), uintptr(unsafe.Pointer(&dy))); hr != 0 {
		dx = 96
	}
	p.setScale(float64(dx) / 96)

	pal := PaletteFor(p.t.dark, true)
	snap := p.t.snap()
	if snap.Title == "" {
		snap.Title = p.t.tip
	}
	lay := BuildLayout(snap, pal, p.scale, p)
	p.paint(lay, pal)

	toRect := func(r rect) geom.Rect {
		return geom.Rect{X: int(r.Left), Y: int(r.Top), W: int(r.Right - r.Left), H: int(r.Bottom - r.Top)}
	}
	r := PlacePopup(anchor, toRect(mi.Work), toRect(mi.Monitor), lay.W, lay.H, int(math.Round(12*p.scale)))
	p.rect = r
	pSetWindowPos.Call(p.hwnd, hwndTopmost, uintptr(r.X), uintptr(r.Y), uintptr(r.W), uintptr(r.H), swpNoActivate)
	pInvalidateRect.Call(p.hwnd, 0, 0)
}

// setScale recreates the fonts when the scale changes.
func (p *popup) setScale(s float64) {
	if s == p.scale && p.fonts[0].h[0] != 0 {
		return
	}
	p.scale = s
	p.freeFonts()
	quality := byte(antialiasedQuality) // grayscale anti-aliasing on a translucent background, avoids color fringes
	for k := FontKind(0); k < fontCount; k++ {
		spec := FontSpec[k]
		fs := &p.fonts[k]
		fs.h[0] = createFont(spec.Size*s, spec.Weight, quality, "Segoe UI Variable Text")
		fs.h[1] = createFont(spec.Size*s, spec.Weight, quality, "Microsoft YaHei UI")
		for _, h := range fs.h {
			pSelectObject.Call(p.mdc, h)
			var tm textMetric
			pGetTextMetricsW.Call(p.mdc, uintptr(unsafe.Pointer(&tm)))
			fs.asc, fs.dsc = max(fs.asc, tm.Ascent), max(fs.dsc, tm.Descent)
		}
	}
	p.iconPix = nil
}

// createFont creates a font by em height (pixels).
func createFont(px float64, weight int, quality byte, face string) uintptr {
	lf := logFont{Height: -int32(math.Round(px)), Weight: int32(weight), CharSet: 1, Quality: quality}
	utf16Copy(lf.FaceName[:], face)
	h, _, _ := pCreateFontIndirectW.Call(uintptr(unsafe.Pointer(&lf)))
	return h
}

func (p *popup) freeFonts() {
	for k := range p.fonts {
		for _, h := range p.fonts[k].h {
			if h != 0 {
				pDeleteObject.Call(h)
			}
		}
		p.fonts[k] = fontSet{}
	}
}

// TextWidth implements Measurer: splits the text into Chinese / Western runs and measures each with its own font.
func (p *popup) TextWidth(f FontKind, s string) int {
	w := 0
	for _, run := range SplitRuns(s) {
		w += p.runWidth(f, run)
	}
	return w
}

func (p *popup) runWidth(f FontKind, run TextRun) int {
	u := utf16(run.Text)
	if len(u) == 0 {
		return 0
	}
	pSelectObject.Call(p.mdc, p.fonts[f].h[b2i(run.CJK)])
	var sz [2]int32
	pGetTextExtentPoint32W.Call(p.mdc, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)), uintptr(unsafe.Pointer(&sz[0])))
	return int(sz[0])
}

func utf16(s string) []uint16 {
	var out []uint16
	for _, r := range s {
		if r >= 0x10000 {
			r -= 0x10000
			out = append(out, uint16(0xD800+(r>>10)), uint16(0xDC00+(r&0x3FF)))
		} else {
			out = append(out, uint16(r))
		}
	}
	return out
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ensureDIB (re)creates the two 32-bit top-down DIBs, for presenting and for the mask, in the given size.
func (p *popup) ensureDIB(w, h int) bool {
	if p.dc != 0 && p.w == w && p.h == h {
		return true
	}
	if p.bmp != 0 {
		pSelectObject.Call(p.dc, p.old)
		pDeleteObject.Call(p.bmp)
		p.bmp = 0
	}
	if p.mbmp != 0 {
		pSelectObject.Call(p.mdc, p.mold)
		pDeleteObject.Call(p.mbmp)
		p.mbmp = 0
	}
	if p.dc == 0 {
		p.dc, _, _ = pCreateCompatibleDC.Call(0)
	}
	bi := bitmapInfoHeader{Width: int32(w), Height: -int32(h), Planes: 1, BitCount: 32}
	bi.Size = uint32(unsafe.Sizeof(bi))
	mk := func(bits *unsafe.Pointer) uintptr {
		b, _, _ := pCreateDIBSection.Call(0, uintptr(unsafe.Pointer(&bi)), 0, uintptr(unsafe.Pointer(bits)), 0, 0)
		return b
	}
	p.bmp, p.mbmp = mk(&p.bits), mk(&p.mbits)
	if p.bmp == 0 || p.mbmp == 0 {
		return false
	}
	p.old, _, _ = pSelectObject.Call(p.dc, p.bmp)
	p.mold, _, _ = pSelectObject.Call(p.mdc, p.mbmp)
	p.w, p.h = w, h
	return true
}

// paint draws the layout into the presenting DIB.
func (p *popup) paint(lay Layout, pal Palette) {
	if lay.W <= 0 || lay.H <= 0 || !p.ensureDIB(lay.W, lay.H) {
		return
	}
	pGdiFlush.Call()
	c := &Canvas{W: lay.W, H: lay.H, Pix: unsafe.Slice((*uint8)(p.bits), lay.W*lay.H*4)}
	mask := unsafe.Slice((*uint8)(p.mbits), lay.W*lay.H*4)
	c.Clear(pal.Bg)
	// Mask: white text on black for the dark theme, black text on white for the light theme (GDI anti-aliasing is gamma-adjusted for
	// the text and background colors, so this brings the stroke weight closer to system text).
	inverted := !pal.Dark
	fill := uint8(0)
	if inverted {
		fill = 255
	}
	for i := range mask {
		mask[i] = fill
	}
	pSetBkMode.Call(p.mdc, bkTransparent)
	pSetTextAlign.Call(p.mdc, taBaseline)
	if inverted {
		pSetTextColor.Call(p.mdc, 0)
	} else {
		pSetTextColor.Call(p.mdc, 0xFFFFFF)
	}
	for _, op := range lay.Ops {
		switch op.Kind {
		case OpFill:
			c.FillRRect(op.R, op.Radius, op.Color)
		case OpStroke:
			c.StrokeRRect(op.R, op.Radius, op.Width, op.Color)
		case OpCircle:
			c.FillCircle(op.R.X+op.R.W/2, op.R.Y+op.R.H/2, op.R.W/2, op.Color)
		case OpIcon:
			sz := int(op.R.W)
			if p.iconSize != sz || p.iconPix == nil {
				p.iconPix, _ = IconImage(p.t.ico, sz)
				p.iconSize = sz
			}
			if p.iconPix != nil {
				c.DrawImage(p.iconPix, sz, sz, int(op.R.X), int(op.R.Y))
			}
		case OpText:
			p.drawText(op)
		}
	}
	pGdiFlush.Call()
	for _, op := range lay.Ops {
		if op.Kind == OpText {
			c.BlendMask(mask, int(op.R.X)-1, int(op.R.Y), int(math.Ceil(op.R.Right()))+1, int(math.Ceil(op.R.Bottom())), op.Color, inverted)
		}
	}
}

// drawText draws one line of text into the mask DC with its alignment (Chinese / Western runs switch fonts and share a baseline).
func (p *popup) drawText(op Op) {
	runs := SplitRuns(op.Text)
	widths := make([]int, len(runs))
	total := 0
	for i, r := range runs {
		widths[i] = p.runWidth(op.Font, r)
		total += widths[i]
	}
	x := int(op.R.X)
	switch op.Align {
	case AlignCenter:
		x += int(math.Round((op.R.W - float64(total)) / 2))
	case AlignRight:
		x = int(op.R.Right()) - total
	}
	fs := p.fonts[op.Font]
	base := int(math.Round(op.R.Y + (op.R.H-float64(fs.asc+fs.dsc))/2 + float64(fs.asc)))
	for i, r := range runs {
		u := utf16(r.Text)
		pSelectObject.Call(p.mdc, fs.h[b2i(r.CJK)])
		pTextOutW.Call(p.mdc, uintptr(x), uintptr(base), uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)))
		x += widths[i]
	}
}

func (p *popup) free() {
	p.freeFonts()
	if p.bmp != 0 {
		pSelectObject.Call(p.dc, p.old)
		pSelectObject.Call(p.mdc, p.mold)
	}
	for _, h := range []uintptr{p.bmp, p.mbmp} {
		if h != 0 {
			pDeleteObject.Call(h)
		}
	}
	for _, h := range []uintptr{p.dc, p.mdc} {
		if h != 0 {
			pDeleteDC.Call(h)
		}
	}
}
