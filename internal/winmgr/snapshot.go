package winmgr

// Snapshot: monitors, slots, windows and processes collected in one go, with instance recognition, slot occupancy and
// slot picking.

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/i18n"
	"github.com/bugstan/wingrid/internal/instance"
	"github.com/bugstan/wingrid/internal/layout"
)

// Snapshot is the state of monitors, slots, windows and processes collected in one go.
type Snapshot struct {
	Mons     []geom.Monitor
	AllSlots []geom.Slot // all slots computed from the current monitors
	Slots    []geom.Slot // usable slots, without those on yielded monitors
	// Yielded are the monitors that actually get no slots: those yielded explicitly plus the primary monitor if
	// yielded by default (not opened with reclaim); with slots given by WINGRID_SLOTS the primary is not yielded by
	// default
	Yielded []string
	Notes   []string
	Wins    []Window // all top-level windows (Z order)
	Procs   map[uint32]*Proc
	// Reserved are the slots taken by registered instances (including those whose window cannot be seen because it is
	// minimized or on another virtual desktop), filled in by the caller from the registrations; slot picking treats
	// them as occupied.
	Reserved []Reservation
}

// Take collects a snapshot. yielded are the explicitly yielded monitors, primaryOpen the primary monitors opened with
// reclaim (any other primary is yielded by default); slots on yielded monitors are not assigned.
func Take(yielded, primaryOpen []string) (*Snapshot, error) {
	mons, err := ListMonitors()
	if err != nil {
		return nil, err
	}
	procs, err := ListProcs()
	if err != nil {
		return nil, err
	}
	all, notes := geom.ComputeSlots(mons)
	if !PrimaryDefaultYield() {
		all, notes = FixedSlots(SlotRects, mons)
	}
	eff, yn := effectiveYield(mons, yielded, primaryOpen, PrimaryDefaultYield())
	notes = append(notes, yn...)
	return &Snapshot{Mons: mons, AllSlots: all, Slots: layout.FilterYielded(all, eff), Yielded: eff, Notes: notes, Wins: ListWindows(), Procs: procs}, nil
}

// InstanceOf returns the instance information if the PID is the main process of a Chrome instance.
func (s *Snapshot) InstanceOf(pid uint32) (instance.Info, bool) {
	p := s.Procs[pid]
	if p == nil {
		return instance.Info{}, false
	}
	return instance.Of(p.Args)
}

// InstancePIDs returns the main processes of all Chrome instances (sorted by port).
func (s *Snapshot) InstancePIDs() []uint32 {
	var out []uint32
	for pid := range s.Procs {
		if _, ok := s.InstanceOf(pid); ok {
			out = append(out, pid)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, _ := s.InstanceOf(out[i])
		b, _ := s.InstanceOf(out[j])
		return a.Port < b.Port
	})
	return out
}

// InstanceByPort returns the Chrome instance's main process for the public port.
func (s *Snapshot) InstanceByPort(port int) *Proc {
	for pid, p := range s.Procs {
		if info, ok := s.InstanceOf(pid); ok && info.Port == port {
			return p
		}
	}
	return nil
}

// ChromeWindows returns the top-level browser windows of the PID (including minimized ones), those not minimized
// first.
func (s *Snapshot) ChromeWindows(pid uint32) []Window {
	var out []Window
	for _, w := range s.Wins {
		if w.PID == pid && IsChromeWindow(w) {
			out = append(out, w)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return !out[i].Iconic && out[j].Iconic })
	return out
}

// MainWindow returns the instance's main window: the registered window (0x… form, may be empty) if it is still a
// browser window of the PID, otherwise the first of ChromeWindows that is not a UserWindow (DevTools,
// picture-in-picture etc.), or the first one if all are. Popup windows opened by the page with window.open are
// stacked with the main window in the same slot and are often above it, so the first of ChromeWindows is not good
// enough.
func (s *Snapshot) MainWindow(pid uint32, registered string) (Window, bool) {
	ws := s.ChromeWindows(pid)
	hs := make([]uintptr, len(ws))
	user := make([]bool, len(ws))
	for i, w := range ws {
		hs[i], user[i] = w.HWND, UserWindow(w.WinInfo)
	}
	h, _ := strconv.ParseUint(strings.TrimPrefix(strings.ToLower(registered), "0x"), 16, 64)
	i := PickMain(hs, user, uintptr(h))
	if i < 0 {
		return Window{}, false
	}
	return ws[i], true
}

// Stacked returns the stacked windows of the instances (all windows of an instance with popup windows, and single
// windows larger than their slot such as a normal window left after the main window closed; all must have the stacked
// shape, see StackedWindows / StackShape). A UserWindow such as DevTools or picture-in-picture is not a window of the
// instance and occupies slots by the usual 10% threshold.
func (s *Snapshot) Stacked() map[uintptr]bool {
	byPID := map[uint32][]uintptr{}
	wins := map[uintptr]Window{}
	for _, pid := range s.InstancePIDs() {
		for _, w := range s.ChromeWindows(pid) {
			if UserWindow(w.WinInfo) {
				continue
			}
			byPID[pid] = append(byPID[pid], w.HWND)
			wins[w.HWND] = w
		}
	}
	return StackedWindows(byPID,
		func(h uintptr) bool { return Oversized(wins[h].Frame, wins[h].Zoomed, s.AllSlots) },
		func(h uintptr) bool { return StackShape(wins[h].Frame, wins[h].Zoomed, s.AllSlots) })
}

// occupyFrame returns the rectangle a window occupies slots with: a stacked window counts only for the slot it is in
// (StackedFrame), others with their visible frame.
func (s *Snapshot) occupyFrame(w Window, stacked map[uintptr]bool) geom.Rect {
	if stacked[w.HWND] {
		return StackedFrame(w.Frame, s.AllSlots)
	}
	return w.Frame
}

// Eligible returns the windows that count for occupancy, except those in skip.
func (s *Snapshot) Eligible(skip map[uintptr]bool) []Window {
	var out []Window
	for _, w := range s.Wins {
		if !skip[w.HWND] && Eligible(w.WinInfo) {
			out = append(out, w)
		}
	}
	return out
}

// Frames returns the visible frames of the windows.
func Frames(ws []Window) []geom.Rect {
	rs := make([]geom.Rect, len(ws))
	for i, w := range ws {
		rs[i] = w.Frame
	}
	return rs
}

// MonitorOf returns the name of the monitor the rectangle overlaps most.
func (s *Snapshot) MonitorOf(r geom.Rect) string {
	best, name := int64(0), ""
	for _, m := range s.Mons {
		if a := geom.Intersect(r, m.Bounds).Area(); a > best {
			best, name = a, m.Device
		}
	}
	return name
}

// OnScreen reports whether the rectangle intersects some monitor (including the primary, which is also cut into slots
// and can be assigned after reclaim).
func (s *Snapshot) OnScreen(r geom.Rect) bool { return geom.OnAnyMonitor(r, s.Mons) }

// HwndStr formats a window handle as 0x….
func HwndStr(h uintptr) string { return fmt.Sprintf("0x%X", h) }

// SlotStatuses returns the occupancy of all slots (including those on yielded monitors, marked yielded).
func (s *Snapshot) SlotStatuses() []SlotStatus {
	el := s.Eligible(nil)
	stacked := s.Stacked()
	usable := map[int]bool{}
	for _, sl := range s.Slots {
		usable[sl.No] = true
	}
	out := make([]SlotStatus, 0, len(s.AllSlots))
	for _, sl := range s.AllSlots {
		j := SlotStatus{Slot: sl, Free: true, Yielded: !usable[sl.No]}
		for _, w := range el {
			if r := geom.OverlapRatio(s.occupyFrame(w, stacked), sl.Rect); r > geom.OccupyRatio {
				o := Occupant{HWND: HwndStr(w.HWND), PID: w.PID, Title: w.Title, Ratio: float64(int(r*1000)) / 1000}
				if p := s.Procs[w.PID]; p != nil {
					o.Process = p.Exe
				}
				if info, ok := s.InstanceOf(w.PID); ok {
					o.Port = info.Port
				}
				j.Occupants = append(j.Occupants, o)
				if o.Port != 0 {
					j.Free = false
				}
			}
		}
		// The slot of a registered instance counts as occupied even if its window is minimized or on another virtual
		// desktop, consistent with slot picking.
		for _, r := range s.Reserved {
			if r.Slot != sl.No {
				continue
			}
			seen := false
			for _, o := range j.Occupants {
				if o.PID == r.PID && o.Port != 0 {
					seen = true
				}
			}
			if !seen {
				o := Occupant{PID: r.PID, Title: i18n.T("(registered, window not visible)", "（已登记，窗口不可见）")}
				if r.PID == 0 {
					o.Title = i18n.T("(assigned, starting)", "（已分配，正在启动）")
				}
				if p := s.Procs[r.PID]; p != nil {
					o.Process = p.Exe
				}
				if info, ok := s.InstanceOf(r.PID); ok {
					o.Port = info.Port
				}
				j.Occupants = append(j.Occupants, o)
			}
			j.Free = false
		}
		out = append(out, j)
	}
	return out
}

// ErrSlotsFull means every usable slot is occupied by an instance.
type ErrSlotsFull struct{ N int }

func (e ErrSlotsFull) Error() string {
	return fmt.Sprintf(i18n.T("all %d usable slots are occupied by instances (see wingrid slots)", "%d 个可用格子都已被实例占用（wingrid slots 查看）"), e.N)
}

// FreeSlots treats only instances as hard occupancy (a stacked window counts only for the slot it is in, see
// Stacked); ordinary windows only affect the priority of the candidates.
func (s *Snapshot) FreeSlots(skip map[uintptr]bool) []geom.Slot {
	var occupied, ordinary []geom.Rect
	stacked := s.Stacked()
	for _, w := range s.Eligible(skip) {
		if _, ok := s.InstanceOf(w.PID); ok {
			occupied = append(occupied, s.occupyFrame(w, stacked))
		} else {
			ordinary = append(ordinary, w.Frame)
		}
	}
	free := WithoutReserved(geom.FreeSlots(s.Slots, occupied), s.Reserved, s.selfPIDs(skip))
	clear := geom.FreeSlots(free, ordinary)
	preferred := map[int]bool{}
	for _, sl := range clear {
		preferred[sl.No] = true
	}
	sort.SliceStable(free, func(i, j int) bool { return preferred[free[i].No] && !preferred[free[j].No] })
	return free
}

// selfPIDs looks up the processes of the windows in skip (the instance's own PID, including minimized windows).
func (s *Snapshot) selfPIDs(skip map[uintptr]bool) map[uint32]bool {
	if len(skip) == 0 {
		return nil
	}
	pids := map[uint32]bool{}
	for _, w := range s.Wins {
		if skip[w.HWND] {
			pids[w.PID] = true
		}
	}
	return pids
}

// PickSlot checks a requested slot and the previous slot only against other instances; new assignments prefer an
// unobstructed position. skip are the instance's own windows, which do not count as occupying.
func (s *Snapshot) PickSlot(want, prefer int, skip map[uintptr]bool) (geom.Slot, error) {
	free := s.FreeSlots(skip)
	isFree := func(no int) (geom.Slot, bool) {
		for _, f := range free {
			if f.No == no {
				return f, true
			}
		}
		return geom.Slot{}, false
	}
	if want != 0 {
		if _, ok := geom.FindSlot(s.Slots, want); !ok {
			return geom.Slot{}, fmt.Errorf(i18n.T("slot %d is not available (%d in total; slots on yielded monitors cannot be used)", "没有可用的格子 %d（共 %d 个；让出显示器上的格子不可用）"), want, len(s.Slots))
		}
		if sl, ok := isFree(want); ok {
			return sl, nil
		}
		return geom.Slot{}, fmt.Errorf(i18n.T("slot %d is occupied by another instance (see wingrid slots)", "格子 %d 已被其他实例占用（wingrid slots 查看）"), want)
	}
	if prefer != 0 {
		if sl, ok := isFree(prefer); ok {
			return sl, nil
		}
	}
	if len(free) == 0 {
		return geom.Slot{}, ErrSlotsFull{len(s.Slots)}
	}
	return free[0], nil
}

// OwnWindows returns the set of all browser windows of the PID (they do not count as occupying when picking a slot).
func (s *Snapshot) OwnWindows(pid uint32) map[uintptr]bool {
	skip := map[uintptr]bool{}
	for _, w := range s.ChromeWindows(pid) {
		skip[w.HWND] = true
	}
	return skip
}
