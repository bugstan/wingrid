package chromeproc

// Model of Chrome's screen DIP coordinates, which --window-position / --window-size use. It follows ui/display/win/screen_win.cc
// (CreateDisplayFromDisplayInfo, DisplayInfosToScreenWinDisplays, DIPToScreenRect), scaling_util.cc and display_layout.cc in Chromium, rounding
// step by step in float like the C++ code. Measured with Chrome 154 on 2026-10-02: 8 startup positions match the model to the pixel (see
// screen_test.go).
//
// With a forced device scale (--force-device-scale-factor) the result differs from "global physical coordinates ÷ scale":
//   - the DIP rectangle of each screen is first divided by the scale once, and the constructor of Display divides it by the forced scale again
//     (SetScaleAndBounds), so its size is the physical size ÷ scale² (2560×1600 → 1138×711); the work area is set separately and divided only once;
//   - the arrangement is a tree built from the primary screen along physically touching edges; offsets are divided only once, and the screens are
//     then joined one by one using the sizes above;
//   - a window is converted by the screen whose DIP rectangle overlaps it most (the nearest if none overlaps): physical = physical origin of the
//     screen + (DIP - DIP origin of the screen) × scale (rounded); the size is the enclosing rectangle of the DIP rectangle × scale.
//
// On the test machine the primary screen is 2560×1440 at the origin, so the DIP origin of the right screen is (1138,0) rather than (1707,0), and
// that of the left portrait screen is (-640,-268) rather than (-960,-268).
// Because sizes and offsets are divided by different factors, the joined DIP rectangles may overlap (for example, a portrait screen below the
// primary one reaching under the right one); Chrome then moves the later screens apart with DeIntersectDisplays, see deIntersect.

import (
	"math"
	"sort"

	"github.com/bugstan/wingrid/internal/geom"
)

// screen is the physical rectangle of a screen and its DIP rectangle in Chrome.
type screen struct{ px, dip geom.Rect }

type side int

const (
	sideTop side = iota
	sideRight
	sideBottom
	sideLeft
)

// placement is the position of a child screen relative to its parent (DisplayPlacement); fromEnd is OffsetReference::BOTTOM_RIGHT.
type placement struct {
	parent, child int
	side          side
	offset        int
	fromEnd       bool
}

// Explicit conversions to float32 round at every step, so that the compiler cannot fuse operations (FMA) and round differently from Chrome.
func floorF(v float32) int { return int(math.Floor(float64(v))) }
func ceilF(v float32) int  { return int(math.Ceil(float64(v))) }
func roundF(v float32) int { return int(math.Round(float64(v))) } // base::ClampRound: rounds to nearest, .5 away from 0

// byBounds is gfx::Rect::SetByBounds.
func byBounds(l, t, r, b int) geom.Rect { return geom.Rect{X: l, Y: t, W: max(r-l, 0), H: max(b-t, 0)} }

// scaleEnclosing is gfx::ScaleToEnclosingRect(r, s).
func scaleEnclosing(r geom.Rect, s float32) geom.Rect {
	if s == 1 {
		return r
	}
	x, y := floorF(float32(float32(r.X)*s)), floorF(float32(float32(r.Y)*s))
	right, bottom := x, y
	if r.W != 0 {
		right = ceilF(float32(float32(r.Right()) * s))
	}
	if r.H != 0 {
		bottom = ceilF(float32(float32(r.Bottom()) * s))
	}
	return byBounds(x, y, right, bottom)
}

// The next two are FloorIgnoringError / CeilIgnoringError of rect_conversions.cc, with kDisplaySizeAllowanceEpsilon of Display as the error.
const displayEpsilon = float32(0.01)

func floorIgnoringError(f float32) int {
	if r := roundF(f); float32(math.Abs(float64(float32(float32(r)-f)))) < displayEpsilon {
		return r
	}
	return floorF(f)
}

func ceilIgnoringError(f float32) int {
	if r := roundF(f); float32(math.Abs(float64(float32(float32(r)-f)))) < displayEpsilon {
		return r
	}
	return ceilF(f)
}

// invScaleEnclosed is Display::SetScaleAndBounds: RectF(r).InvScale(s) followed by ToEnclosedRectIgnoringError.
func invScaleEnclosed(r geom.Rect, s float32) geom.Rect {
	x, y := float32(float32(r.X)/s), float32(float32(r.Y)/s)
	w, h := float32(float32(r.W)/s), float32(float32(r.H)/s)
	left, top := ceilIgnoringError(x), ceilIgnoringError(y)
	right, bottom := left, top
	if w != 0 {
		right = floorIgnoringError(float32(x + w))
	}
	if h != 0 {
		bottom = floorIgnoringError(float32(y + h))
	}
	return byBounds(left, top, right, bottom)
}

// touching is DisplayInfosTouch: the physical rectangles touch at an edge or a corner.
func touching(a, b geom.Rect) bool {
	maxLeft, maxTop := max(a.X, b.X), max(a.Y, b.Y)
	minRight, minBottom := min(a.Right(), b.Right()), min(a.Bottom(), b.Bottom())
	return (maxLeft == minRight && a.Y <= b.Bottom() && b.Y <= a.Bottom()) ||
		(maxTop == minBottom && a.X <= b.Right() && b.X <= a.Right())
}

// scaleOffset is ScaleOffset of scaling_util.cc.
func scaleOffset(length int, s float32, offset int) int {
	scaled := float32(float32(length) / s)
	percent := float32(float32(offset) / float32(length))
	return floorF(float32(scaled * percent))
}

// placementOf is CalculateDisplayPlacement (physical rectangles, offset divided by the scale once).
func placementOf(parent, cur geom.Rect, s float32) (side, int, bool) {
	maxLeft, maxTop := max(parent.X, cur.X), max(parent.Y, cur.Y)
	minRight, minBottom := min(parent.Right(), cur.Right()), min(parent.Bottom(), cur.Bottom())
	var sd side
	switch {
	case maxLeft == minRight && maxTop == minBottom: // touching at a corner
		switch {
		case parent.Bottom() == maxTop:
			sd = sideBottom
		case parent.X == maxLeft:
			sd = sideLeft
		default:
			sd = sideTop
		}
	case maxLeft == minRight && parent.Y <= cur.Bottom() && cur.Y <= parent.Bottom():
		sd = sideRight
		if parent.X == maxLeft {
			sd = sideLeft
		}
	default:
		sd = sideBottom
		if parent.Y == maxTop {
			sd = sideTop
		}
	}
	pb, pe, cb, ce := parent.Y, parent.Bottom(), cur.Y, cur.Bottom()
	if sd == sideTop || sd == sideBottom {
		pb, pe, cb, ce = parent.X, parent.Right(), cur.X, cur.Right()
	}
	pe, cb, ce = pe-pb, cb-pb, ce-pb
	switch {
	case pe == ce && cb != 0:
		return sd, 0, true
	case 0 <= cb && cb <= pe:
		return sd, scaleOffset(pe, s, cb), false
	case 0 <= ce && ce <= pe:
		return sd, scaleOffset(pe, s, pe-ce), true
	default:
		return sd, scaleOffset(ce-cb, s, cb), false
	}
}

// layoutScreens lays out the DIP rectangles of the screens like Chrome (same order as mons). With double true it follows the current behavior
// under a forced scale (sizes divided twice), with false sizes are divided only once (in case Chrome changes this). It returns nil if there is
// no primary screen with its origin at (0,0) (Chrome then uses a fallback display).
func layoutScreens(mons []geom.Rect, s float32, double bool) []screen {
	primary := -1
	out := make([]screen, len(mons))
	for i, m := range mons {
		d := scaleEnclosing(m, float32(1)/s)
		if double {
			d = invScaleEnclosed(d, s)
		}
		out[i] = screen{px: m, dip: d}
		if primary < 0 && m.X == 0 && m.Y == 0 {
			primary = i
		}
	}
	if primary < 0 {
		return nil
	}
	// Build the tree from the primary screen along physical contact (DisplayInfosToScreenWinDisplays). Parents come before children, so the placements can be applied in order (ApplyDisplayPlacement).
	var pls []placement
	var remaining []int
	for i := range mons {
		if i != primary {
			remaining = append(remaining, i)
		}
	}
	for stack := []int{primary}; len(stack) > 0; {
		p := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		var rest []int
		for _, c := range remaining {
			if !touching(mons[p], mons[c]) {
				rest = append(rest, c)
				continue
			}
			sd, off, fromEnd := placementOf(mons[p], mons[c], s)
			pls = append(pls, placement{parent: p, child: c, side: sd, offset: off, fromEnd: fromEnd})
			stack = append(stack, c)
		}
		remaining = rest
	}
	for _, pl := range pls {
		pb, tb := out[pl.parent].dip, out[pl.child].dip
		off := pl.offset
		if pl.side == sideTop || pl.side == sideBottom {
			if pl.fromEnd {
				off = pb.W - off - tb.W
			}
			off = max(min(off, pb.W), -tb.W)
		} else {
			if pl.fromEnd {
				off = pb.H - off - tb.H
			}
			off = max(min(off, pb.H), -tb.H)
		}
		o := geom.Rect{X: pb.X, Y: pb.Y, W: tb.W, H: tb.H}
		switch pl.side {
		case sideTop:
			o.X, o.Y = o.X+off, o.Y-tb.H
		case sideRight:
			o.X, o.Y = o.X+pb.W, o.Y+off
		case sideBottom:
			o.X, o.Y = o.X+off, o.Y+pb.H
		case sideLeft:
			o.X, o.Y = o.X-tb.W, o.Y+off
		}
		out[pl.child].dip = o
	}
	if len(pls) > 0 { // without any placement ApplyToDisplayList returns right away and does not resolve overlaps
		deIntersect(out, primary, pls)
	}
	return out
}

// deIntersect is DeIntersectDisplays of display_layout.cc: it moves apart screens whose DIP rectangles still overlap after joining.
// The screens are sorted by tree depth (primary 0, screens outside the tree last), then by the squared distance of the top-left corner from the
// origin; each one in turn is moved clear of the settled screens before it. For each direction it computes a shift that removes the overlap and
// takes the one with the smaller absolute value (horizontal if equal); the direction depends on which side of the origin the top-left corner
// is, not on which screen it overlaps.
// Chrome's last sort criterion is the display ID (on Windows a hash of adapter and target ID, which cannot be derived from the rectangles).
// The order of mons replaces it here, which matters only when two overlapping screens have the same depth and the same distance.
// Changing parents (MaybeReparentTargetDisplay, UpdatePlacementList) only updates the placement records and moves no screen, so it is left out.
func deIntersect(out []screen, primary int, pls []placement) {
	parent := make(map[int]int, len(pls))
	for _, pl := range pls {
		parent[pl.child] = pl.parent
	}
	depth := func(i int) int { // GetDisplayTreeDepth
		d := 0
		for i != primary && d < 100 {
			d++
			p, ok := parent[i]
			if !ok {
				return 100
			}
			i = p
		}
		return d
	}
	order := make([]int, len(out))
	for i := range order {
		order[i] = i
	}
	dist := func(i int) int64 { x, y := int64(out[i].dip.X), int64(out[i].dip.Y); return x*x + y*y }
	sort.SliceStable(order, func(a, b int) bool {
		i, j := order[a], order[b]
		if di, dj := depth(i), depth(j); di != dj {
			return di < dj
		}
		return dist(i) < dist(j)
	})
	for k := 1; k < len(order); k++ {
		t := &out[order[k]].dip
		for _, j := range order[:k] {
			src := out[j].dip
			if in := geom.Intersect(src, *t); in.W <= 0 || in.H <= 0 {
				continue
			}
			var dx, dy int // CalculateOffsetX / CalculateOffsetY
			if t.X >= 0 {
				dx = src.Right() - t.X
			} else {
				dx = -(t.Right() - src.X)
			}
			if t.Y >= 0 {
				dy = src.Bottom() - t.Y
			} else {
				dy = -(t.Bottom() - src.Y)
			}
			if dx == 0 && dy == 0 {
				continue
			}
			if abs(dx) <= abs(dy) {
				dy = 0
			} else {
				dx = 0
			}
			t.X, t.Y = t.X+dx, t.Y+dy
		}
	}
}

func abs(v int) int { return max(v, -v) }

// rectDistance is SquaredDistanceBetweenRects: the negative intersection area if the rectangles intersect, otherwise the squared distance between them.
func rectDistance(a, b geom.Rect) int64 {
	if in := geom.Intersect(a, b); in.W > 0 && in.H > 0 {
		return -in.Area()
	}
	dx := int64(max(0, b.X-a.Right(), a.X-b.Right()))
	dy := int64(max(0, b.Y-a.Bottom(), a.Y-b.Bottom()))
	return dx*dx + dy*dy
}

// windowRect is DIPToScreenRect(nullptr, d): the physical rectangle (including the invisible frame) of a window Chrome creates with DIP rectangle d.
func windowRect(ss []screen, d geom.Rect, s float32) geom.Rect {
	best := 0
	for i := range ss {
		if rectDistance(d, ss[i].dip) < rectDistance(d, ss[best].dip) {
			best = i
		}
	}
	sc := ss[best]
	x := roundF(float32(float32(float32(d.X-sc.dip.X)*s) + float32(sc.px.X)))
	y := roundF(float32(float32(float32(d.Y-sc.dip.Y)*s) + float32(sc.px.Y)))
	e := scaleEnclosing(d, s)
	return geom.Rect{X: x, Y: y, W: e.W, H: e.H}
}

// ownerOf returns the index of the monitor with the largest intersection with r, or -1 if none intersects. Explorer uses this rule (the primary
// monitor if none intersects) when a window is shown to decide which taskbar gets its button.
func ownerOf(mons []geom.Rect, r geom.Rect) int {
	best, area := -1, int64(0)
	for i, m := range mons {
		if a := geom.Intersect(r, m).Area(); a > area {
			best, area = i, a
		}
	}
	return best
}

// nearestOf returns the index of the monitor nearest to r.
func nearestOf(mons []geom.Rect, r geom.Rect) int {
	best := 0
	for i := range mons {
		if rectDistance(r, mons[i]) < rectDistance(r, mons[best]) {
			best = i
		}
	}
	return best
}

func roundDiv(v int, scale float64) int { return int(math.Round(float64(v) / scale)) }

// box is a range of DIP origins (both ends included).
type box struct{ x0, x1, y0, y1 int }

// insideBox returns the DIP origins at which the window, converted by this screen, lies entirely inside it. The far ends are 1 smaller because
// the physical size of the window is the enclosing rectangle of the DIP rectangle × scale, which may be 1 pixel larger than r.
func insideBox(sc screen, r geom.Rect, scale float64) box {
	return box{sc.dip.X, sc.dip.X + int(math.Floor(float64(sc.px.W-r.W)/scale)) - 1,
		sc.dip.Y, sc.dip.Y + int(math.Floor(float64(sc.px.H-r.H)/scale)) - 1}
}

// coverBox returns the origins at which DIP rectangle d overlaps the DIP rectangle of the screen most: a side shorter than the screen lies entirely
// inside it, a longer one covers it completely. Within this range Chrome converts by this screen, unless another screen overlaps d
// even more, which the caller checks.
func coverBox(sc screen, d geom.Rect) box {
	b := sc.dip
	x0, x1 := b.X, b.Right()-d.W
	if d.W > b.W {
		x0, x1 = x1, x0
	}
	y0, y1 := b.Y, b.Bottom()-d.H
	if d.H > b.H {
		y0, y1 = y1, y0
	}
	return box{x0, x1, y0, y1}
}

func (b box) and(o box) box {
	return box{max(b.x0, o.x0), min(b.x1, o.x1), max(b.y0, o.y0), min(b.y1, o.y1)}
}

// clamp moves the origin of d to the nearest point of the range; it returns false if the range is empty.
func (b box) clamp(d geom.Rect) (geom.Rect, bool) {
	if b.x0 > b.x1 || b.y0 > b.y1 {
		return d, false
	}
	d.X, d.Y = min(max(d.X, b.x0), b.x1), min(max(d.Y, b.y0), b.y1)
	return d, true
}

// approach starts at a, which satisfies valid, and bisects toward e along the axes (vertical, horizontal, vertical); it returns the nearest position that still satisfies valid.
func approach(a, e geom.Rect, valid func(geom.Rect) bool) geom.Rect {
	along := func(p geom.Rect, horizontal bool) geom.Rect {
		at := func(v int) geom.Rect {
			q := p
			if horizontal {
				q.X = v
			} else {
				q.Y = v
			}
			return q
		}
		lo, hi := p.Y, e.Y
		if horizontal {
			lo, hi = p.X, e.X
		}
		if valid(at(hi)) {
			return at(hi)
		}
		for hi-lo > 1 || lo-hi > 1 {
			if mid := lo + (hi-lo)/2; valid(at(mid)) {
				lo = mid
			} else {
				hi = mid
			}
		}
		return at(lo)
	}
	return along(along(along(a, false), true), false)
}

// ToDIP converts rectangle r in physical pixels (a slot) into the screen DIPs of --window-position / --window-size so that Chrome creates the window
// on the monitor of r right away. When a window is shown, Explorer decides by the monitor it intersects which taskbar gets its button (the
// primary monitor if it intersects none), and later moves the button only when the window's "nearest monitor" changes. A window created off
// screen and then moved into its slot would therefore keep its button on the taskbar of the primary monitor.
//
// The DIP position that creates the window exactly at r follows from the model above. The "sizes divided twice" it relies on looks like a
// Chrome bug; so that windows do not flash on the primary monitor if Chrome fixes it one day, the position must also belong to the target
// monitor and stay off the primary one in the layout with "sizes divided once". If it does not, the nearest position valid in both layouts
// is used (the window first appears elsewhere on the same monitor, then winmgr moves it into its slot); if no position satisfies both (such
// as vertically offset monitors with slots almost as high as the monitor), only the current behavior counts. Of the 12 slots on the test
// machine (4-pixel gaps), 4, 5, 9 and 10 are created exactly in place, 3, 7 and 11 are off by 1 pixel, and the others first appear elsewhere
// on the same monitor. Slots on the primary monitor (used once it is opened with reclaim) only have to belong to the primary monitor.
// If mons is empty or has no primary monitor with its origin at (0,0), it falls back to global physical coordinates ÷ scale; if r is outside
// all monitors (development slots), it is converted by the nearest one.
func ToDIP(r geom.Rect, mons []geom.Monitor, scale float64) geom.Rect {
	s := float32(scale)
	naive := geom.Rect{X: roundDiv(r.X, scale), Y: roundDiv(r.Y, scale), W: roundDiv(r.W, scale), H: roundDiv(r.H, scale)}
	px := make([]geom.Rect, len(mons))
	primary := -1
	for i, m := range mons {
		px[i] = m.Bounds
		if m.Primary {
			primary = i
		}
	}
	cur, alt := layoutScreens(px, s, true), layoutScreens(px, s, false)
	if cur == nil || alt == nil {
		return naive
	}
	target := ownerOf(px, r)
	base := target
	if base < 0 {
		base = nearestOf(px, r)
	}
	exact := geom.Rect{X: cur[base].dip.X + roundDiv(r.X-px[base].X, scale), Y: cur[base].dip.Y + roundDiv(r.Y-px[base].Y, scale), W: naive.W, H: naive.H}
	// The window (including the invisible frame) must belong to the target monitor. Slots not on the primary monitor must not touch it; slots on
	// the primary monitor (used once it is opened with reclaim) must not touch any other. With sizes divided twice, the DIP rectangle of the
	// primary monitor is only 1/1.5 of its physical size, so slots on its right side cannot be created in place; the window only has to
	// appear entirely on the primary monitor first, without reaching into another one.
	fits := func(ss []screen, d geom.Rect) bool {
		w := windowRect(ss, d, s)
		if ownerOf(px, w) != target {
			return false
		}
		if target == primary {
			for i := range px {
				if i != primary && geom.Intersect(w, px[i]).Area() > 0 {
					return false
				}
			}
			return true
		}
		return primary < 0 || geom.Intersect(w, px[primary]).Area() == 0
	}
	both := func(d geom.Rect) bool { return fits(cur, d) && fits(alt, d) }
	curOnly := func(d geom.Rect) bool { return fits(cur, d) }
	if both(exact) || target < 0 {
		return exact
	}
	// Start where the window lies entirely inside the target monitor and overlaps its DIP rectangle most, then approach exact axis by axis.
	bc, ba := insideBox(cur[base], r, scale).and(coverBox(cur[base], exact)), insideBox(alt[base], r, scale).and(coverBox(alt[base], exact))
	if a, ok := bc.and(ba).clamp(exact); ok && both(a) {
		return approach(a, exact, both)
	}
	if curOnly(exact) {
		return exact
	}
	if a, ok := bc.clamp(exact); ok && curOnly(a) {
		return approach(a, exact, curOnly)
	}
	return exact
}
