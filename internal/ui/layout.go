package ui

// Layout of the popup panel (pure logic): computes the window size and drawing operations from the snapshot, palette, scale and text
// measurement; the Windows side draws the operations. Sizes are defined in logical pixels at 96 DPI, multiplied by the scale
// (monitor DPI / 96) and rounded to physical pixels, so edges fall on whole pixels and stay sharp.

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/i18n"
)

// FontKind is a font size level (Win11 type ramp).
type FontKind int

const (
	FontTitle   FontKind = iota // 14px semibold: title
	FontBody                    // 13px: list text
	FontSmall                   // 12px: secondary information
	FontCaption                 // 12px semibold: section captions
	FontTiny                    // 11px: slot numbers, monitor labels, legend
	fontCount
)

// FontSpec is the font size (em height in logical pixels) and weight.
var FontSpec = [fontCount]struct {
	Size   float64
	Weight int
}{
	FontTitle:   {14, 600},
	FontBody:    {13, 400},
	FontSmall:   {12, 400},
	FontCaption: {12, 600},
	FontTiny:    {11, 400},
}

// Align is the horizontal alignment of text.
type Align int

const (
	AlignLeft Align = iota
	AlignCenter
	AlignRight
)

// OpKind is the kind of a drawing operation.
type OpKind int

const (
	OpFill   OpKind = iota // filled rounded rectangle
	OpStroke               // inner stroke of a rounded rectangle
	OpCircle               // dot (R is its bounding square)
	OpText                 // single line of text, vertically centered in R, already truncated to its width
	OpIcon                 // application icon (R is a square in whole pixels)
)

// Op is one drawing operation (physical pixels).
type Op struct {
	Kind   OpKind
	R      FRect
	Radius float64
	Width  float64
	Color  RGBA
	Text   string
	Font   FontKind
	Align  Align
}

// Measurer measures the width of a single line of text (physical pixels, scale included).
type Measurer interface {
	TextWidth(f FontKind, s string) int
}

// Section is the position of one section (card) in the panel, for tests and hit checks.
type Section struct {
	Name string
	R    FRect
}

// Layout is the result of the layout.
type Layout struct {
	W, H     int
	Ops      []Op
	Sections []Section
	Slots    []FRect // slot squares in the order of Snapshot.Slots
}

// Constants in logical pixels.
const (
	popW        = 400 // panel width
	pad         = 16  // outer margin
	headH       = 32  // title row
	iconSz      = 20  // title icon
	capH        = 24  // section caption
	cardPad     = 8   // card padding
	cardRad     = 6   // card corner radius
	secGap      = 8   // gap between sections
	gridMaxH    = 120 // maximum height of the slot diagram (when drawn by physical size, slots of a laptop screen must stay wide enough for the slot number)
	monGap      = 16  // gap between monitors
	slotGap     = 2   // gap between slot squares (1 on each side)
	labelLineH  = 15  // line height of monitor labels (position, model and refresh rate take a line each, wrapped if too long)
	legendH     = 20  // legend row
	instRowH    = 26  // instance identity row
	instDetailH = 20  // instance request and cleanup status rows
	lockRowH    = 24  // lock row
	noteRowH    = 22  // notice row
	colGap      = 6   // column gap
)

// Instance column widths (logical pixels): slot, port, status dot, uptime, version; the owner takes the rest.
const (
	colSlot = 42
	colPort = 38
	colDot  = 14
	colUp   = 54
	colVer  = 92
)

// FitText truncates text to maxW, ending in an ellipsis if it is too long; returns just the ellipsis if not even one character plus the
// ellipsis fits.
func FitText(m Measurer, f FontKind, s string, maxW int) string {
	if maxW <= 0 {
		return ""
	}
	if m.TextWidth(f, s) <= maxW {
		return s
	}
	r := []rune(s)
	lo, hi := 0, len(r) // find the largest n for which r[:n]+"…" fits
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if m.TextWidth(f, string(r[:mid])+"…") <= maxW {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return string(r[:lo]) + "…"
}

type builder struct {
	s     float64 // scale
	m     Measurer
	p     Palette
	ops   []Op
	x, cw float64 // left edge and width of the content area
}

func (b *builder) px(v float64) float64 { return math.Round(v * b.s) }

func (b *builder) text(r FRect, s string, f FontKind, col RGBA, al Align) {
	s = FitText(b.m, f, s, int(r.W))
	if s == "" {
		return
	}
	b.ops = append(b.ops, Op{Kind: OpText, R: r, Text: s, Font: f, Color: col, Align: al})
}

func (b *builder) fill(r FRect, rad float64, col RGBA) {
	b.ops = append(b.ops, Op{Kind: OpFill, R: r, Radius: rad, Color: col})
}

func (b *builder) sep(x, y, w float64) {
	b.fill(FRect{x, y, w, math.Max(1, math.Floor(b.s))}, 0, b.p.Sep)
}

// BuildLayout lays out the panel: title row, slot diagram, instance list, locks, recent notices.
func BuildLayout(snap Snapshot, p Palette, scale float64, m Measurer) Layout {
	b := &builder{s: scale, m: m, p: p}
	W := b.px(popW)
	b.x, b.cw = b.px(pad), W-2*b.px(pad)
	var lay Layout

	// Title row: icon, title ("wingrid" by default), uptime of serve
	y := b.px(12)
	isz := b.px(iconSz)
	b.ops = append(b.ops, Op{Kind: OpIcon, R: FRect{b.x, y + math.Round((b.px(headH)-isz)/2), isz, isz}})
	up := fmt.Sprintf(i18n.T("Up %s", "已运行 %s"), FormatDur(snap.ServeUptime))
	upW := math.Min(float64(m.TextWidth(FontSmall, up)), b.cw/2)
	tx := b.x + isz + b.px(8)
	title := snap.Title
	if title == "" {
		title = "wingrid"
	}
	b.text(FRect{tx, y, b.x + b.cw - upW - b.px(8) - tx, b.px(headH)}, title, FontTitle, p.Text, AlignLeft)
	b.text(FRect{b.x + b.cw - upW, y, upW, b.px(headH)}, up, FontSmall, p.Text2, AlignRight)
	y += b.px(headH) + b.px(4)

	section := func(name, caption string, innerH float64, draw func(inner FRect)) {
		b.text(FRect{b.x, y, b.cw, b.px(capH)}, caption, FontCaption, p.Text2, AlignLeft)
		y += b.px(capH)
		card := FRect{b.x, y, b.cw, innerH + 2*b.px(cardPad)}
		b.fill(card, b.px(cardRad), p.Card)
		b.ops = append(b.ops, Op{Kind: OpStroke, R: card, Radius: b.px(cardRad), Width: math.Max(1, math.Floor(b.s)), Color: p.Stroke})
		lay.Sections = append(lay.Sections, Section{name, card})
		draw(card.Inset(b.px(cardPad)))
		y += card.H + b.px(secGap)
	}

	// Slot diagram
	gl := gridLayout(snap, b)
	section("slots", i18n.T("Slots", "格子"), gl.h, func(in FRect) {
		lay.Slots = b.drawGrid(snap.Slots, gl, in)
	})

	// Instance list
	n := max(1, len(snap.Instances))
	section("instances", fmt.Sprintf(i18n.T("Instances (%d)", "实例（%d）"), len(snap.Instances)), float64(n)*(b.px(instRowH)+2*b.px(instDetailH)), func(in FRect) {
		if len(snap.Instances) == 0 {
			b.text(FRect{in.X, in.Y, in.W, b.px(instRowH)}, i18n.T("No instances", "没有实例"), FontBody, p.Text2, AlignLeft)
			return
		}
		for i, it := range snap.Instances {
			ry := in.Y + float64(i)*(b.px(instRowH)+2*b.px(instDetailH))
			if i > 0 {
				b.sep(in.X, ry, in.W)
			}
			b.instRow(FRect{in.X, ry, in.W, b.px(instRowH)}, it)
			b.text(FRect{in.X, ry + b.px(instRowH), in.W, b.px(instDetailH)}, it.LastRequest, FontSmall, p.Text2, AlignLeft)
			b.text(FRect{in.X, ry + b.px(instRowH) + b.px(instDetailH), in.W, b.px(instDetailH)}, it.CleanupStatus, FontSmall, p.Text2, AlignLeft)
		}
	})

	// Locks
	locks := DisplayLocks(snap.Locks)
	section("locks", i18n.T("Locks", "锁"), float64(len(locks))*b.px(lockRowH), func(in FRect) {
		for i, l := range locks {
			b.lockRow(FRect{in.X, in.Y + float64(i)*b.px(lockRowH), in.W, b.px(lockRowH)}, l)
		}
	})

	// Recent notices (at most 3)
	notes := snap.Notices
	if len(notes) > 3 {
		notes = notes[len(notes)-3:]
	}
	section("notices", i18n.T("Recent notices", "最近提醒"), float64(max(1, len(notes)))*b.px(noteRowH), func(in FRect) {
		if len(notes) == 0 {
			b.text(FRect{in.X, in.Y, in.W, b.px(noteRowH)}, i18n.T("No notices", "暂无提醒"), FontSmall, p.Text2, AlignLeft)
			return
		}
		for i, t := range notes {
			r := FRect{in.X, in.Y + float64(i)*b.px(noteRowH), in.W, b.px(noteRowH)}
			d := b.px(4)
			b.ops = append(b.ops, Op{Kind: OpCircle, R: FRect{r.X + b.px(2), r.Y + math.Round((r.H-d)/2), d, d}, Color: p.Text2})
			b.text(FRect{r.X + b.px(12), r.Y, r.W - b.px(12), r.H}, t, FontSmall, p.Text, AlignLeft)
		}
	})

	y += b.px(pad) - b.px(secGap)
	lay.W, lay.H, lay.Ops = int(W), int(y), b.ops
	return lay
}

func (b *builder) instRow(r FRect, it InstView) {
	p := b.p
	x := r.X
	col := func(w float64) FRect {
		c := FRect{x, r.Y, w, r.H}
		x += w + b.px(colGap)
		return c
	}
	slot := "—"
	if it.Slot > 0 {
		slot = fmt.Sprintf(i18n.T("Slot %d", "格子%d"), it.Slot)
	}
	fixed := b.px(colSlot) + b.px(colPort) + b.px(colDot) + b.px(colUp) + b.px(colVer) + 5*b.px(colGap)
	owner := it.Owner
	if owner == "" {
		owner = "?"
	}
	b.text(col(b.px(colSlot)), slot, FontBody, p.Text, AlignLeft)
	b.text(col(r.W-fixed), owner, FontBody, p.Text, AlignLeft)
	b.text(col(b.px(colPort)), fmt.Sprint(it.Port), FontBody, p.Text, AlignLeft)
	dc := col(b.px(colDot))
	d := b.px(8)
	b.ops = append(b.ops, Op{Kind: OpCircle, R: FRect{dc.X + math.Round((dc.W-d)/2), dc.Y + math.Round((dc.H-d)/2), d, d}, Color: p.StatusColor(it.Status, it.Hold)})
	b.text(col(b.px(colUp)), FormatDur(it.Uptime), FontSmall, p.Text2, AlignRight)
	b.text(col(b.px(colVer)), ShortVersion(it.Version), FontSmall, p.Text2, AlignRight)
}

func (b *builder) lockRow(r FRect, l LockView) {
	p := b.p
	d := b.px(8)
	dot := p.Grey
	if l.Holder != "" {
		dot = p.Accent
	}
	b.ops = append(b.ops, Op{Kind: OpCircle, R: FRect{r.X + b.px(3), r.Y + math.Round((r.H-d)/2), d, d}, Color: dot})
	nameX := r.X + b.px(colDot) + b.px(colGap)
	nameW := math.Max(b.px(52), float64(b.m.TextWidth(FontBody, LockLabel("rec")))) // the English label is wider than 52
	b.text(FRect{nameX, r.Y, nameW, r.H}, LockLabel(l.Name), FontBody, p.Text, AlignLeft)
	qw := 0.0
	if l.Queue > 0 {
		qw = b.px(64)
		b.text(FRect{r.Right() - qw, r.Y, qw, r.H}, fmt.Sprintf(i18n.T("%d waiting", "排队 %d"), l.Queue), FontSmall, p.Text2, AlignRight)
	}
	hx := nameX + nameW + b.px(colGap)
	hw := r.Right() - hx - qw
	if qw > 0 {
		hw -= b.px(colGap)
	}
	if l.Holder == "" {
		b.text(FRect{hx, r.Y, hw, r.H}, i18n.T("Free", "空闲"), FontBody, p.Text2, AlignLeft)
	} else {
		b.text(FRect{hx, r.Y, hw, r.H}, l.Holder, FontBody, p.Text, AlignLeft)
	}
}

// WrapText wraps text into lines no wider than maxW. It splits at " · " first: a part that fits stays on the line of the previous one
// (joined with " · "), otherwise it starts a new line. A single part that does not fit is broken at spaces, then by character.
// Returns nil if maxW <= 0.
func WrapText(m Measurer, f FontKind, s string, maxW int) []string {
	if maxW <= 0 || strings.TrimSpace(s) == "" {
		return nil
	}
	fits := func(t string) bool { return m.TextWidth(f, t) <= maxW }
	var lines []string
	cur := ""
	push := func() {
		if cur != "" {
			lines = append(lines, cur)
			cur = ""
		}
	}
	// add appends a part (without separator) to the current line; sep is what joins it to the current line
	var add func(seg, sep string)
	add = func(seg, sep string) {
		if cur != "" && fits(cur+sep+seg) {
			cur += sep + seg
			return
		}
		push()
		if fits(seg) {
			cur = seg
			return
		}
		// A single part does not fit: break at spaces if there are any, otherwise by character
		if words := strings.Fields(seg); len(words) > 1 {
			for _, w := range words {
				add(w, " ")
			}
			return
		}
		r := []rune(seg)
		for len(r) > 0 {
			n := 1
			for n < len(r) && fits(string(r[:n+1])) {
				n++
			}
			cur = string(r[:n])
			r = r[n:]
			if len(r) > 0 {
				push()
			}
		}
	}
	for _, seg := range strings.Split(s, " · ") {
		if seg = strings.TrimSpace(seg); seg != "" {
			add(seg, " · ")
		}
	}
	push()
	return lines
}

// monGroup is one monitor: its slots, area in the diagram (physical pixels), label and placeholder text.
type monGroup struct {
	name    string // device name (SlotView.Monitor)
	caption string // label (position + model + refresh rate)
	idx     []int  // indexes into Snapshot.Slots
	bbox    geom.Rect
	// holder not empty: the whole monitor is drawn as a gray placeholder with this text and without slots (a primary monitor that is
	// not open, a yielded monitor, a monitor without slots)
	holder string
	// keepSlots: a yielded / not open monitor still has instances (they could not be moved and wait in place), so its slots are drawn
	// as usual (the remaining ones as "yielded") and the holder text follows the label; the diagram then matches the instance
	// windows actually on the monitor
	keepSlots bool
	// phys is the physical size of a pixel (inches, from the monitor diagonal); 0 if unknown
	phys float64
	// Layout results (panel pixels): k is the ratio of physical pixels of this monitor to panel pixels (differs between monitors when
	// drawn by physical size)
	k, col, gw, gh float64
	labels         []string // wrapped label (also takes the placeholder text if it does not fit in the block)
	inside         []string // wrapped placeholder text inside the block
}

type gridGeom struct {
	groups []monGroup
	k      float64 // ratio of physical pixels to panel pixels
	h      float64 // height of the card content (squares + monitor labels + legend)
	blockH float64 // height of the squares area
	labelH float64 // height of the label area (most lines x line height)
}

// holderText is the placeholder text of a whole monitor; empty means the slots are drawn as usual.
func holderText(sc ScreenView, slots int) string {
	switch {
	case sc.Yielded && sc.Primary:
		return i18n.T("Primary · not open", "主屏 · 未开放")
	case sc.Yielded:
		return i18n.T("Yielded", "已让出")
	case slots == 0:
		return i18n.T("No slots", "没有格子")
	}
	return ""
}

// gridLayout groups the slots by monitor and lays them out. All monitors are drawn (in their actual left-to-right order, using the
// work area); those not open, yielded or without slots become a gray placeholder (slots are still drawn on a yielded / not open
// monitor that has instances, see monGroup.keepSlots). If every monitor has a physical size (SizeInch), all are scaled uniformly by
// physical size, showing their actual relative sizes (pixel densities differ: a 16-inch 2560x1600 laptop screen is much smaller
// than a 27-inch 2560x1440 primary monitor); otherwise they are scaled uniformly by pixels.
// Each monitor takes one column, at least an even share of the width unless other squares need more. The position, model and
// refresh rate of the label take a line each and are shown in full within the column width (wrapped if too long).
func gridLayout(snap Snapshot, b *builder) gridGeom {
	var g gridGeom
	find := func(name string) int {
		for k := range g.groups {
			if g.groups[k].name == name {
				return k
			}
		}
		return -1
	}
	for _, sc := range snap.Screens {
		g.groups = append(g.groups, monGroup{name: sc.Device, caption: sc.Caption, bbox: sc.Rect})
	}
	for i, s := range snap.Slots {
		if j := find(s.Monitor); j >= 0 {
			g.groups[j].idx = append(g.groups[j].idx, i)
		}
	}
	for i, sc := range snap.Screens {
		gr := &g.groups[i]
		gr.holder = holderText(sc, len(gr.idx))
		for _, si := range gr.idx {
			switch snap.Slots[si].Kind {
			case KindInstance, KindHold, KindBad:
				gr.keepSlots = gr.holder != ""
			}
		}
		if d := math.Hypot(float64(sc.Bounds.W), float64(sc.Bounds.H)); sc.SizeInch > 0 && d > 0 {
			gr.phys = sc.SizeInch / d
		}
		// The slots are outside the work area of this monitor (a development instance puts WINGRID_SLOTS off screen): use the bounding
		// rectangle of the slots instead
		var bb geom.Rect
		outside := false
		for k, si := range gr.idx {
			r := snap.Slots[si].Rect
			outside = outside || geom.Intersect(r, sc.Rect) != r
			if k == 0 {
				bb = r
				continue
			}
			x0, y0 := min(bb.X, r.X), min(bb.Y, r.Y)
			x1, y1 := max(bb.Right(), r.Right()), max(bb.Bottom(), r.Bottom())
			bb = geom.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
		}
		if outside {
			gr.bbox = bb
		}
	}
	sort.SliceStable(g.groups, func(i, j int) bool {
		if g.groups[i].bbox.X != g.groups[j].bbox.X {
			return g.groups[i].bbox.X < g.groups[j].bbox.X
		}
		return g.groups[i].bbox.Y < g.groups[j].bbox.Y
	})
	legend := b.px(legendH)
	if len(g.groups) == 0 {
		g.h = b.px(instRowH)
		return g
	}
	inner := b.cw - 2*b.px(cardPad)
	n := float64(len(g.groups))
	// Unit of each monitor: inches per pixel if all groups have a physical size, otherwise 1 for all (by pixels)
	physical := true
	for _, gr := range g.groups {
		physical = physical && gr.phys > 0
	}
	unit := func(gr monGroup) float64 {
		if physical {
			return gr.phys
		}
		return 1
	}
	sumW, maxH := 0.0, 0.0
	for _, gr := range g.groups {
		sumW += float64(gr.bbox.W) * unit(gr)
		maxH = math.Max(maxH, float64(gr.bbox.H)*unit(gr))
	}
	avail := inner - (n-1)*b.px(monGap)
	if sumW <= 0 || maxH <= 0 {
		sumW, maxH = 1, 1
	}
	g.k = math.Min(b.px(gridMaxH)/maxH, avail/sumW)
	g.blockH = math.Round(maxH * g.k)
	// Column widths: a square wider than the even share gets its own width, the other columns share the rest evenly
	fixed := make([]bool, len(g.groups))
	for i := range g.groups {
		gr := &g.groups[i]
		gr.k = g.k * unit(*gr)
		gr.gw = math.Round(float64(gr.bbox.W) * gr.k)
		gr.gh = math.Round(float64(gr.bbox.H) * gr.k)
	}
	rest, free := avail, n
	for changed := true; changed && free > 0; {
		changed = false
		share := math.Floor(rest / free)
		for i := range g.groups {
			if !fixed[i] && g.groups[i].gw > share {
				fixed[i], changed = true, true
				g.groups[i].col = g.groups[i].gw
				rest -= g.groups[i].gw
				free--
			}
		}
	}
	lineH := b.px(labelLineH)
	lines := 1
	for i := range g.groups {
		gr := &g.groups[i]
		if !fixed[i] {
			gr.col = math.Floor(rest / free)
		}
		lw := int(gr.col - b.px(4))
		gr.labels = nil
		for _, seg := range strings.Split(gr.caption, " · ") { // same for all monitors: one line per part, wrapped if a part is too long
			if seg = strings.TrimSpace(seg); seg != "" {
				gr.labels = append(gr.labels, WrapText(b.m, FontTiny, seg, lw)...)
			}
		}
		if gr.holder != "" {
			// The placeholder text goes inside the block if every part fits whole (no broken words), otherwise below the label
			bw := int(gr.gw - b.px(4))
			whole := true
			for _, seg := range strings.Split(gr.holder, " · ") {
				whole = whole && b.m.TextWidth(FontTiny, seg) <= bw
			}
			in := WrapText(b.m, FontTiny, gr.holder, bw)
			if whole && !gr.keepSlots && len(in) > 0 && float64(len(in))*lineH <= gr.gh-b.px(2) {
				gr.inside = in
			} else {
				gr.labels = append(gr.labels, WrapText(b.m, FontTiny, gr.holder, lw)...)
			}
		}
		lines = max(lines, len(gr.labels))
	}
	g.labelH = float64(lines)*lineH + b.px(4)
	g.h = g.blockH + g.labelH + legend
	return g
}

// drawGrid draws the slot squares (or placeholder) of each monitor, the labels and the legend, and returns the position of each slot
// square (zero for slots of a placeholder monitor, which are not drawn).
func (b *builder) drawGrid(slots []SlotView, g gridGeom, in FRect) []FRect {
	p := b.p
	out := make([]FRect, len(slots))
	if len(g.groups) == 0 {
		b.text(FRect{in.X, in.Y, in.W, b.px(instRowH)}, i18n.T("No slots", "没有格子"), FontBody, p.Text2, AlignLeft)
		return out
	}
	total := -b.px(monGap)
	for _, gr := range g.groups {
		total += gr.col + b.px(monGap)
	}
	x := in.X + math.Round((in.W-total)/2)
	half := b.px(slotGap) / 2
	lineH := b.px(labelLineH)
	drawn := map[string]bool{}
	for _, gr := range g.groups {
		bx := x + math.Round((gr.col-gr.gw)/2)      // squares are centered horizontally in the column
		oy := in.Y + math.Round((g.blockH-gr.gh)/2) // a shorter group is centered vertically
		if gr.holder != "" && !gr.keepSlots {
			r := FRect{bx + half, oy + half, gr.gw - 2*half, gr.gh - 2*half}
			b.fill(r, b.px(3), p.KindColor(KindYielded))
			b.ops = append(b.ops, Op{Kind: OpStroke, R: r, Radius: b.px(3), Width: math.Max(1, math.Floor(b.s)), Color: p.Stroke})
			ty := r.Y + math.Round((r.H-float64(len(gr.inside))*lineH)/2)
			for i, t := range gr.inside {
				b.text(FRect{r.X, ty + float64(i)*lineH, r.W, lineH}, t, FontTiny, p.Text2, AlignCenter)
			}
		} else {
			for _, i := range gr.idx {
				s := slots[i]
				r := FRect{
					X: bx + math.Round(float64(s.Rect.X-gr.bbox.X)*gr.k) + half,
					Y: oy + math.Round(float64(s.Rect.Y-gr.bbox.Y)*gr.k) + half,
					W: math.Round(float64(s.Rect.W)*gr.k) - 2*half,
					H: math.Round(float64(s.Rect.H)*gr.k) - 2*half,
				}
				out[i] = r
				fill := p.KindColor(s.Kind)
				b.fill(r, b.px(3), fill)
				if s.Kind == KindFree || s.Kind == KindYielded {
					b.ops = append(b.ops, Op{Kind: OpStroke, R: r, Radius: b.px(3), Width: math.Max(1, math.Floor(b.s)), Color: p.Stroke})
				}
				if r.W >= b.px(14) && r.H >= b.px(14) {
					b.text(r, fmt.Sprint(s.No), FontTiny, p.OnColor(fill), AlignCenter)
				}
				k := s.Kind
				if k == "" {
					k = KindFree
				}
				drawn[k] = true
			}
		}
		// The label is centered below its column and wrapped to the column width
		for i, t := range gr.labels {
			b.text(FRect{x, in.Y + g.blockH + b.px(2) + float64(i)*lineH, gr.col, lineH}, t, FontTiny, p.Text2, AlignCenter)
		}
		x += gr.col + b.px(monGap)
	}
	// Legend: only slot states that were drawn, in fixed order; what does not fit is left out
	ly := in.Y + g.blockH + g.labelH
	lx := in.X
	for _, k := range kindOrder {
		if !drawn[k] {
			continue
		}
		label := KindLabel(k)
		sw := b.px(10)
		tw := float64(b.m.TextWidth(FontTiny, label))
		if lx+sw+b.px(4)+tw > in.Right() {
			break
		}
		sr := FRect{lx, ly + math.Round((b.px(legendH)-sw)/2), sw, sw}
		b.fill(sr, b.px(2), p.KindColor(k))
		if k == KindFree || k == KindYielded {
			b.ops = append(b.ops, Op{Kind: OpStroke, R: sr, Radius: b.px(2), Width: math.Max(1, math.Floor(b.s)), Color: p.Stroke})
		}
		b.text(FRect{lx + sw + b.px(4), ly, tw, b.px(legendH)}, label, FontTiny, p.Text2, AlignLeft)
		lx += sw + b.px(4) + tw + b.px(12)
	}
	return out
}
