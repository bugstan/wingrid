package winmgr

// Popup windows: windows opened by the page with window.open do not go through CDP; Chrome opens another top-level
// window (a small popup with a features argument, a normal window without). An instance's popup windows are stacked
// with its main window in the same slot (they take no slot of their own; a normal window that does not fit covers as
// little of other slots as possible, see PopupRect), get WS_EX_NOACTIVATE and are placed without activation. Out of
// the slot they are put back after RestoreDelayMS like the main window; when the main window changes slots (restore,
// move, relayout) they follow at once.
// All windows of an instance are positioned by geometry (placePopup, also for the main window through PlaceMain)
// without telling main and popup windows apart. When the main window is closed while a popup window remains, window
// tracking picks the instance's current window by geometry (PickWindow) and the remaining window stays in the
// instance's slot.
// Windows the browser opens for the user (undocked DevTools, topmost windows such as picture-in-picture, see
// UserWindow) and windows that appear during Hold are not stacked, not moved and not used as the instance's window
// (see ClassifyNew).
// For picking slots and slot status a stacked window counts only for the slot it is in (see StackedWindows /
// StackedFrame / StackShape / Oversized); the part reaching into a neighboring slot does not occupy it. A window
// maximized or stretched beyond the stacked shape is not stacked and occupies every slot it covers by the 10%
// threshold as usual.
// This is the pure logic; the Win32 part is in tracker_windows.go.

import (
	"strings"

	"github.com/bugstan/wingrid/internal/geom"
)

// PopupCandidate reports whether a new window of the instance's process is a browser window other than the main
// window: a visible top-level Chrome browser window, not a tool window, without an owner (owned windows are Chrome's
// own auxiliary windows such as bubbles) and not the main window. The title may still be empty at this point and is
// not required. Whether it is stacked is decided by ClassifyNew.
func PopupCandidate(w WinInfo, owned, isMain bool) bool {
	return !isMain && !owned && NoActivateCandidate(w)
}

// wsExTopmost is the topmost window style (WS_EX_TOPMOST).
const wsExTopmost = 0x00000008

// devtoolsTitles are the beginnings of the titles of undocked DevTools windows: "DevTools - URL" once the front end
// is loaded (localized by the browser UI language), possibly a devtools:// URL before that.
var devtoolsTitles = []string{"DevTools", "开发者工具", "開發人員工具", "devtools://"}

// UserWindow reports whether a browser window of the instance was opened by the browser for the user rather than by
// the page with window.open: undocked DevTools (by title, which may still be empty when the window appears, so it is
// checked again every round) and topmost windows such as picture-in-picture (WS_EX_TOPMOST). These windows are not
// stacked, not moved and not used as the instance's window; they occupy slots by the usual 10% threshold and only get
// WS_EX_NOACTIVATE.
func UserWindow(w WinInfo) bool {
	if w.ExStyle&wsExTopmost != 0 {
		return true
	}
	for _, p := range devtoolsTitles {
		if strings.HasPrefix(w.Title, p) {
			return true
		}
	}
	return false
}

// PopupKind is the classification of a new window.
type PopupKind int

const (
	NotPopup   PopupKind = iota // not a browser window other than the main window (main window, bubble, tool window, invisible, etc.)
	PopupStack                  // popup window opened by the page: stacked into the instance's slot
	PopupUser                   // window the browser opened for the user (UserWindow): left alone
	PopupHeld                   // appeared during Hold (including Bring to front): the user is working with this instance, so it is the user's and left alone
)

// ClassifyNew classifies a new window of the instance's process: PopupCandidate recognizes browser windows, then
// UserWindow and windows that appeared during Hold are excluded. A window is classified only when first seen
// (PopupUser / PopupHeld are left alone from then on); if the title of a registered popup window later becomes
// DevTools, window tracking switches it to left alone.
func ClassifyNew(w WinInfo, owned, isMain, hold bool) PopupKind {
	switch {
	case !PopupCandidate(w, owned, isMain):
		return NotPopup
	case UserWindow(w):
		return PopupUser
	case hold:
		return PopupHeld
	}
	return PopupStack
}

// PopupPlan is the result of one check of a popup window.
type PopupPlan int

const (
	PopupInPlace PopupPlan = iota // in place
	PopupNow                      // place at once: never placed, or the slot changed (wingrid's own change, no need to wait)
	PopupLater                    // moved away / minimized / maximized: like the main window, put back after RestoreDelayMS without new activity
)

// PlanPopup decides from the observation o, the instance's current slot, and the slot placedSlot and the visible
// frame placed read back at the last placement (nil if never placed).
func PlanPopup(o Observe, slot geom.Rect, placedSlot, placed *geom.Rect) PopupPlan {
	switch {
	case placedSlot == nil || *placedSlot != slot:
		return PopupNow
	case Misplaced(o, slot, placed):
		return PopupLater
	}
	return PopupInPlace
}

// PopupRect picks a position for a popup window that does not fit the slot (normal windows have a minimum width:
// about 759 physical pixels at the forced scale of 1.5, wider than a slot): the window is aligned to the left or
// right and the top or bottom edge of the slot, so that the overhang first avoids other monitors and then covers as
// little as possible of the other slots on the same monitor (reaching outside the desktop is free); ties go to the
// top left. mons are the rectangles of all monitors; the slot's monitor is the one it intersects most (if none, all
// count as other monitors).
func PopupRect(slot geom.Rect, size geom.Size, mons []geom.Rect) geom.Rect {
	own, best := -1, int64(0)
	for i, m := range mons {
		if a := geom.Intersect(slot, m).Area(); a > best {
			own, best = i, a
		}
	}
	xs, ys := []int{slot.X}, []int{slot.Y}
	if size.W > slot.W {
		xs = append(xs, slot.Right()-size.W)
	}
	if size.H > slot.H {
		ys = append(ys, slot.Bottom()-size.H)
	}
	var out geom.Rect
	var outOther, outSpill int64 = -1, -1
	for _, y := range ys {
		for _, x := range xs {
			r := geom.Rect{X: x, Y: y, W: size.W, H: size.H}
			var other, spill int64
			for i, m := range mons {
				a := geom.Intersect(r, m).Area()
				if i == own {
					spill = a - geom.Intersect(r, slot).Area()
				} else {
					other += a
				}
			}
			if outOther < 0 || other < outOther || other == outOther && spill < outSpill {
				out, outOther, outSpill = r, other, spill
			}
		}
	}
	return out
}

// placePopup places a window of the instance (popup and main windows alike, see PlaceMain) into the slot (requesting
// the slot size) and, if the size read back does not fit (larger than the slot), places it again at the position from
// PopupRect. It returns the visible frame read back. Normal windows have a minimum width, so a request for the slot
// size at the slot's top left would reach out to the right (from the right column of the left monitor onto the
// primary monitor). The first top left corner is therefore already picked by PopupRect with the current width cur.W
// (Chrome has already enlarged a new window to its minimum width; anything wider than NormalMaxFrameW, the upper
// bound of a normal window's minimum width, was maximized or stretched and is capped to it, so that the first
// placement does not land in a neighboring slot or on another monitor) and the slot height (the height can always
// shrink to the slot; a larger current height means nothing, for example when following from a slot on the right
// monitor to a shorter one on the left). The slot size requested first is often unreachable, so it uses try (one
// attempt, no retries). If the size read back is even larger than expected from the current width, the window most
// likely came from a monitor with another DPI and Chrome applied the suggested rectangle (app windows do this too),
// so the slot size is tried once more on the target monitor. After that place is used with the size read back (which
// is reachable): a window that really does not fit is mostly right at the first attempt, and one that does fit is put
// back into the slot.
func placePopup(h uintptr, slot, cur geom.Rect, mons func() []geom.Rect, try, place func(uintptr, geom.Rect) geom.Rect) geom.Rect {
	ms := mons()
	w := max(slot.W, min(cur.W, NormalMaxFrameW()))
	guess := PopupRect(slot, geom.Size{W: w, H: slot.H}, ms)
	first := geom.Rect{X: guess.X, Y: guess.Y, W: slot.W, H: slot.H}
	fr := try(h, first)
	if fr.W > w+PlaceTolerance || fr.H > slot.H+PlaceTolerance {
		fr = try(h, first)
	}
	if fr.W <= slot.W && fr.H <= slot.H {
		if near(fr, slot) {
			return fr
		}
		return place(h, slot)
	}
	t := PopupRect(slot, geom.Size{W: fr.W, H: fr.H}, ms)
	if near(fr, t) {
		return fr
	}
	return place(h, t)
}

// PickMain finds the main window among the instance's browser windows (hwnds in Z order; user[i] means the window is
// a UserWindow): the registered window if it still exists, otherwise the first that is not a UserWindow, or the first
// one if all are; -1 without windows. Popup windows are stacked with the main window in the same slot and are often
// above it, so Z order alone cannot identify the main window.
func PickMain(hwnds []uintptr, user []bool, registered uintptr) int {
	if len(hwnds) == 0 {
		return -1
	}
	for i, h := range hwnds {
		if registered != 0 && h == registered {
			return i
		}
	}
	for i := range hwnds {
		if !user[i] {
			return i
		}
	}
	return 0
}

// PickWindow picks the instance's current window by geometry among its n browser windows (in Z order), when it has
// not been found yet (starting) or was closed (for example the main window is closed and a popup window remains). It
// skips the windows in skip (left alone: DevTools, picture-in-picture, those that appeared during Hold) and prefers
// one that is in the instance's slot (inSlot) and not minimized, then one not minimized (like FindMainWindow), then
// the first; -1 if there is no candidate (windows that are left alone are never picked, even if nothing else
// remains).
func PickWindow(n int, inSlot, iconic, skip func(int) bool) int {
	first, shown := -1, -1
	for i := range n {
		switch {
		case skip(i):
			continue
		case !iconic(i) && inSlot(i):
			return i
		case !iconic(i) && shown < 0:
			shown = i
		case first < 0:
			first = i
		}
	}
	if shown >= 0 {
		return shown
	}
	return first
}

// StackedWindows returns the stacked windows of the instances. byPID holds each instance's browser windows (without
// UserWindow): all windows of an instance that has several (main window plus popup windows), and single windows
// accepted by alone (stacked shape larger than their slot, such as a normal window left after the main window closed,
// see Oversized); both must also satisfy shape (the stacked shape, see StackShape). A stacked window occupies only
// the slot it is in (StackedFrame): a normal window does not fit and reaches into the neighboring slot (about 18% in
// slots 1 to 3 of the right monitor), and by the 10% threshold the instance of that slot could not be restored to it
// after being dragged away. With several windows, main and popup windows are treated alike whatever is registered
// (the same for an unregistered instance or one registered on a yielded monitor, whose registration does not count).
// An instance with a single window that fits its slot (the usual case) and windows maximized or stretched beyond the
// stacked shape go by the 10% threshold as usual.
func StackedWindows(byPID map[uint32][]uintptr, alone, shape func(uintptr) bool) map[uintptr]bool {
	out := map[uintptr]bool{}
	for _, hs := range byPID {
		for _, h := range hs {
			if shape(h) && (len(hs) > 1 || alone(h)) {
				out[h] = true
			}
		}
	}
	return out
}

// NormalMaxFrameW is the upper bound of the visible frame width of a stacked window (physical pixels): the minimum
// width of a normal window is about 516 logical pixels (including the invisible borders), about 774 at the forced
// scale geom.DeviceScale (the visible frame measures 758). A placed normal window of an instance (a popup window, or
// the one left after the main window closed) is no wider than the larger of this and the slot width.
func NormalMaxFrameW() int { return int(516 * geom.DeviceScale) }

// StackShape reports whether a window has the shape of a placed stacked window: not maximized, in some slot (see
// geom.CurrentSlot), no wider than the larger of the slot width and NormalMaxFrameW, no higher than the slot (each
// with PlaceTolerance). A window the user maximized (including the roughly 2 seconds before it is restored) or
// stretched is not: it occupies every slot it covers by the 10% threshold, so that no other instance is placed under
// it.
func StackShape(frame geom.Rect, zoomed bool, slots []geom.Slot) bool {
	if zoomed {
		return false
	}
	sl, ok := geom.FindSlot(slots, geom.CurrentSlot(frame, slots))
	return ok && frame.W <= max(sl.Rect.W, NormalMaxFrameW())+PlaceTolerance && frame.H <= sl.Rect.H+PlaceTolerance
}

// Oversized reports whether a single window is wider or higher than its slot (see geom.CurrentSlot) but still has the
// stacked shape (StackShape): a placed app window is as large as the slot, so this is a normal window that does not
// fit (such as the popup window left after the main window closed). False when it is in no slot, maximized or larger
// than the stacked shape. It goes by geometry, so the local `slots` / `free` commands agree with serve.
func Oversized(frame geom.Rect, zoomed bool, slots []geom.Slot) bool {
	sl, ok := geom.FindSlot(slots, geom.CurrentSlot(frame, slots))
	return ok && StackShape(frame, zoomed, slots) && (frame.W > sl.Rect.W || frame.H > sl.Rect.H)
}

// StackedFrame returns the rectangle a stacked window occupies: the visible frame clipped to the slot it is in (the
// one with the largest overlap ratio above the occupancy threshold, see geom.CurrentSlot); unchanged when it is in no
// slot (no overlap exceeds the threshold, so it occupies none anyway).
func StackedFrame(frame geom.Rect, slots []geom.Slot) geom.Rect {
	no := geom.CurrentSlot(frame, slots)
	if no == 0 {
		return frame
	}
	sl, _ := geom.FindSlot(slots, no)
	return geom.Intersect(frame, sl.Rect)
}
