package serve

import (
	"path/filepath"

	"github.com/bugstan/wingrid/internal/alloc"
	"github.com/bugstan/wingrid/internal/config"
	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/state"
	"github.com/bugstan/wingrid/internal/winmgr"
)

// Queries of the command line that also work while serve is not running.

// LocalSlots is the output of slots, or of free with only the free ones.
func LocalSlots(freeOnly bool) (any, error) {
	snap, err := localSnapshot()
	if err != nil {
		return nil, err
	}
	if freeOnly {
		free := snap.FreeSlots(nil)
		if free == nil {
			free = []geom.Slot{}
		}
		return map[string]any{"free": free, "notes": snap.Notes}, nil
	}
	return map[string]any{"slots": snap.SlotStatuses(), "monitors": alloc.MonitorsOf(snap.Mons, snap.AllSlots, snap.Slots, snap.Yielded), "notes": snap.Notes, "occupyRatio": geom.OccupyRatio}, nil
}

// LocalWindows is the output of windows; all also lists the excluded windows (with the reason) that are visible.
func LocalWindows(all bool) ([]WinView, error) {
	snap, err := localSnapshot()
	if err != nil {
		return nil, err
	}
	out := []WinView{}
	for _, w := range snap.Wins {
		why := winmgr.ExcludeReason(w.WinInfo)
		if !snap.OnScreen(w.Frame) || (why != "" && (!all || !w.Visible)) {
			continue
		}
		j := winView(snap, w)
		if why != "" {
			j.Excluded, j.Slot, j.Slots = why, 0, nil
		}
		out = append(out, j)
	}
	return out, nil
}

// localSnapshot takes a snapshot. While serve runs, slots are filtered by the yielded monitors it registered, otherwise by the state on disk.
func localSnapshot() (*winmgr.Snapshot, error) {
	var yielded, primaryOpen []string
	st, err := state.Load(filepath.Join(config.Dir(), "state.json"))
	if err == nil {
		yielded, primaryOpen = st.Yielded, st.PrimaryOpen
	}
	snap, terr := winmgr.Take(yielded, primaryOpen)
	if terr != nil {
		return nil, terr
	}
	return snap, nil
}

// LocalStatus builds /status locally when serve is not running (read-only, with the state from disk).
func LocalStatus() (*StatusView, error) {
	snap, err := localSnapshot()
	if err != nil {
		return nil, err
	}
	st, err := state.Load(filepath.Join(config.Dir(), "state.json"))
	if err != nil {
		st = state.NewState()
	}
	s := &server{live: map[int]*liveInst{}}
	return &StatusView{Slots: snap.SlotStatuses(), Instances: s.instancesView(snap, st, idleThreshold()), Locks: st.Locks,
		Monitors: alloc.MonitorsOf(snap.Mons, snap.AllSlots, snap.Slots, snap.Yielded), Yielded: snap.Yielded, LastVersion: st.LastVersion, Notes: snap.Notes}, nil
}
