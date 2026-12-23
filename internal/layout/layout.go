// Package layout reassigns instances to slots after a monitor is yielded or changes, and keeps the records of yielded monitors (pure
// logic).
//
// Conventions (the same for both assignment functions):
//   - instSlots maps port → current slot number (0 or missing means no slot);
//   - occupied maps slot number → whether an ordinary window is there (this only lowers the priority, it does not prevent use).
//     Windows of instances must not be included; the slots held by instances follow from instSlots;
//   - reserved maps slot number → whether it is already taken elsewhere (allocated to a waiting request whose instance is not
//     registered yet); like a slot held by an instance it cannot be a target;
//   - target slots without an ordinary window come first, then in order of number; instances choose in ascending order of
//     (current slot number, port);
//   - instances that get no slot are put in waiting in the same order.
package layout

import (
	"sort"
	"strings"
	"sync"

	"github.com/bugstan/wingrid/internal/geom"
)

// FilterYielded removes the slots on yielded monitors, keeping the order.
func FilterYielded(slots []geom.Slot, yielded []string) []geom.Slot {
	out := make([]geom.Slot, 0, len(slots))
	for _, s := range slots {
		if !isYielded(s.Device, yielded) {
			out = append(out, s)
		}
	}
	return out
}

// EffectiveYielded returns the monitors that actually get no slots (device names, in the order of the yielded records,
// then the primary monitor): the explicitly yielded ones plus a primary monitor not opened by reclaim (the primary
// monitor is yielded by default and left to the user). yielded and primaryOpen both hold geom.Monitor.PrimaryKey
// (device name plus the identity of the monitor). A yield record finds its current monitor by identity (see
// yieldMatch), so the same monitor stays yielded after docking or replugging renumbers DISPLAYn; a record whose monitor
// is not connected does not appear in the result. primaryOpen is compared by the full key, so another monitor that gets
// the same DISPLAYn and becomes primary does not count as open. When the identity of the primary monitor could not be
// read this time (geom.Monitor.IdentityKnown is false, for example while the session is locked or the display mode is
// changing), it cannot be checked and the earlier decision stands: an open record with the same device name still
// counts, so that one failed read does not make its slots come and go. This function keeps no state, so monitors with
// an unread identity are not explicitly yielded here; serve uses YieldMemo.Effective, which keeps the result from the
// last time the identity was read.
func EffectiveYielded(mons []geom.Monitor, yielded, primaryOpen []string) []string {
	return withPrimary(mons, YieldedDevices(mons, yielded), primaryOpen)
}

// withPrimary appends the primary monitor, when it is not open, to the explicitly yielded device names.
func withPrimary(mons []geom.Monitor, explicit, primaryOpen []string) []string {
	out := append([]string(nil), explicit...)
	for _, m := range mons {
		if m.Primary && !primaryOpened(m, primaryOpen) && !isYielded(m.Device, out) {
			out = append(out, m.Device)
		}
	}
	return out
}

// YieldedDevices converts the explicit yield records to the current device names (in the order of the records, see
// yieldMatch). Records whose monitor is not connected, or whose identity could not be read this time, do not appear (no
// state is kept; see YieldMemo for keeping the last result).
func YieldedDevices(mons []geom.Monitor, yielded []string) []string {
	var out []string
	for _, rec := range yielded {
		for _, m := range mons {
			if yieldMatch(m, rec) && !isYielded(m.Device, out) {
				out = append(out, m.Device)
			}
		}
	}
	return out
}

// YieldMemo remembers for each monitor (by device name) what the yield records gave when its identity was last read.
// While the identity cannot be read (session locked, display mode changing), a monitor must not be looked up by the
// DISPLAYn in the record, because after docking or replugging that number may belong to another monitor. Only the last
// result with a known identity can be kept (just as the last refresh rate is kept for display setting changes); a
// monitor whose identity was never read is not yielded. The zero value is ready to use and safe for concurrent use.
type YieldMemo struct {
	mu   sync.Mutex
	last map[string]bool // device name → whether it was yielded when its identity was last read
}

// Devices is like YieldedDevices, but a monitor whose identity cannot be read this time keeps the result of the last
// time it was (after the devices found from the records, in the order of mons); monitors with a known identity update
// the memory.
func (y *YieldMemo) Devices(mons []geom.Monitor, yielded []string) []string {
	out := YieldedDevices(mons, yielded)
	y.mu.Lock()
	defer y.mu.Unlock()
	if y.last == nil {
		y.last = map[string]bool{}
	}
	for _, m := range mons {
		if m.IdentityKnown() {
			y.last[m.Device] = isYielded(m.Device, out)
		}
	}
	for _, m := range mons {
		if !m.IdentityKnown() && y.last[m.Device] && !isYielded(m.Device, out) {
			out = append(out, m.Device)
		}
	}
	return out
}

// Effective is like EffectiveYielded with the explicit part from Devices; explicit is that explicit part.
func (y *YieldMemo) Effective(mons []geom.Monitor, yielded, primaryOpen []string) (eff, explicit []string) {
	explicit = y.Devices(mons, yielded)
	return withPrimary(mons, explicit, primaryOpen), explicit
}

// yieldMatch reports whether the yield record rec (geom.Monitor.PrimaryKey) means monitor m: by device instance ID when
// the identity was read (ignoring DISPLAYn), by the full key when target information was read but there is no device
// instance. When the identity could not be read this time it cannot be decided and does not match (never look up by the
// old device name). A record in another format (only a device name) means no monitor.
func yieldMatch(m geom.Monitor, rec string) bool {
	_, id, ok := strings.Cut(rec, "@")
	switch {
	case !ok, !m.IdentityKnown():
		return false
	case m.ID != "":
		return id == m.ID
	}
	return rec == m.PrimaryKey()
}

// primaryOpened reports whether the primary monitor m has an open record: exactly by PrimaryKey when its identity was
// read, otherwise by device name (see EffectiveYielded).
func primaryOpened(m geom.Monitor, primaryOpen []string) bool {
	if m.IdentityKnown() {
		return isYielded(m.PrimaryKey(), primaryOpen)
	}
	for _, k := range primaryOpen {
		if strings.HasPrefix(k, m.Device+"@") {
			return true
		}
	}
	return false
}

// ApplyYield updates the list of explicitly yielded monitors and the list of open primary monitors for one yield (yield
// is true) or reclaim of monitor m, returning new slices (the arguments are not changed). The yield record is
// m.PrimaryKey() (monitors are recognized by identity, see yieldMatch). The caller must first make sure that the
// identity of m was read (IdentityKnown): otherwise the record of m cannot be found and neither yield nor reclaim takes
// effect (serve reports a conflict, see yieldIdentityError). primaryDefault says that the primary monitor is yielded by
// default (true when slots are computed from the monitors). Then a reclaim of the primary monitor is recorded as open
// (primaryOpen keeps only the PrimaryKey of this one; there is one primary monitor at a time, so old records become
// invalid) and a yield removes the open record. For all other monitors, and for the primary monitor when it is not
// yielded by default (a development instance with slots set by WINGRID_SLOTS), a yield is added to yielded and a
// reclaim removes it. This matches how the lists take effect, EffectiveYielded (primary yielded by default) and yielded
// alone (not by default), so a yield or reclaim always takes effect.
func ApplyYield(yielded, primaryOpen []string, m geom.Monitor, primaryDefault, yield bool) (newYielded, newPrimaryOpen []string) {
	newYielded = make([]string, 0, len(yielded)+1)
	for _, y := range yielded {
		if !yieldMatch(m, y) {
			newYielded = append(newYielded, y)
		}
	}
	if m.Primary && primaryDefault {
		if !yield {
			newPrimaryOpen = []string{m.PrimaryKey()}
		}
		return newYielded, newPrimaryOpen
	}
	newPrimaryOpen = append([]string(nil), primaryOpen...)
	if yield {
		newYielded = append(newYielded, m.PrimaryKey())
	}
	return newYielded, newPrimaryOpen
}

// PrunePrimaryOpen removes open records that no longer match the current primary monitor (that monitor is no longer
// primary, or was replaced by another): opening is valid only for the monitor that was primary at the time of the
// reclaim. After a change the default yield returns even if the old monitor becomes primary again, and another reclaim
// is needed. When it cannot be decided the records are returned unchanged: mons is empty (enumeration failed or all
// monitors are disconnected for the moment), there is no primary monitor, or the identity of the primary monitor could
// not be read this time (geom.Monitor.IdentityKnown is false: the secure desktop is in the foreground while the session
// is locked, or QueryDisplayConfig fails while the display mode is changing, and the fallback key of PrimaryKey differs
// from the usual one).
func PrunePrimaryOpen(mons []geom.Monitor, primaryOpen []string) []string {
	if len(primaryOpen) == 0 {
		return primaryOpen
	}
	keep := ""
	for _, m := range mons {
		if m.Primary {
			if !m.IdentityKnown() {
				return primaryOpen
			}
			keep = m.PrimaryKey()
		}
	}
	if keep == "" {
		return primaryOpen
	}
	var out []string
	for _, k := range primaryOpen {
		if k == keep {
			out = append(out, k)
		}
	}
	return out
}

func isYielded(dev string, yielded []string) bool {
	for _, y := range yielded {
		if y == dev {
			return true
		}
	}
	return false
}

// PlanEvacuation assigns free slots to the instances whose current slot is on a yielded monitor (port → new slot). Free
// means: not on a yielded monitor, not held by another instance and not in reserved; slots with an ordinary window
// (occupied) only come last. Instances that get no slot are put in waiting. Instances whose slot is not in slots (no
// slot, or a slot that no longer exists) are not handled here and stay as they are.
func PlanEvacuation(slots []geom.Slot, yielded []string, instSlots map[int]int, occupied, reserved map[int]bool) (moves map[int]int, waiting []int) {
	onYielded := map[int]bool{}
	for _, s := range slots {
		if isYielded(s.Device, yielded) {
			onYielded[s.No] = true
		}
	}
	taken := copyTrue(reserved)
	var evac []int
	for port, no := range instSlots {
		if onYielded[no] {
			evac = append(evac, port)
		} else if no != 0 {
			taken[no] = true
		}
	}
	sortPorts(evac, instSlots)
	return assign(evac, FilterYielded(slots, yielded), taken, occupied)
}

// Relayout reassigns slots after a monitor change (slots recomputed). Instances whose old slot still exists among the
// new ones (same number, monitor and rectangle) and is not taken stay in place; the others (slot gone, moved, taken by
// another instance or reserved, or no slot before) get the remaining free slots in order of number, and those that do
// not fit are put in waiting. newSlots must not contain yielded monitors (call FilterYielded first); occupied and
// reserved use the new slot numbers. moves holds only the instances to be placed (again); those that stay do not appear
// in the result.
func Relayout(oldSlots, newSlots []geom.Slot, instSlots map[int]int, occupied, reserved map[int]bool) (moves map[int]int, waiting []int) {
	taken := copyTrue(reserved)
	var rest []int
	// Decide in order which instances stay, so that two instances registered in the same slot do not both stay
	ports := make([]int, 0, len(instSlots))
	for port := range instSlots {
		ports = append(ports, port)
	}
	sortPorts(ports, instSlots)
	for _, port := range ports {
		no := instSlots[port]
		o, okOld := geom.FindSlot(oldSlots, no)
		n, okNew := geom.FindSlot(newSlots, no)
		if no != 0 && okOld && okNew && o.Device == n.Device && o.Rect == n.Rect && !taken[no] {
			taken[no] = true
			continue
		}
		rest = append(rest, port)
	}
	return assign(rest, newSlots, taken, occupied)
}

// copyTrue copies the keys of m whose value is true (m may be nil), as the initial taken of assign.
func copyTrue(m map[int]bool) map[int]bool {
	out := map[int]bool{}
	for k, v := range m {
		if v {
			out[k] = true
		}
	}
	return out
}

// sortPorts sorts in ascending order of (current slot number, port); those without a slot (0) come last.
func sortPorts(ports []int, instSlots map[int]int) {
	key := func(p int) int {
		if n := instSlots[p]; n > 0 {
			return n
		}
		return int(^uint(0) >> 1)
	}
	sort.Slice(ports, func(i, j int) bool {
		a, b := key(ports[i]), key(ports[j])
		if a != b {
			return a < b
		}
		return ports[i] < ports[j]
	})
}

// assign gives out unobstructed slots first and covers ordinary windows when there are not enough; instances never share a slot.
func assign(ports []int, slots []geom.Slot, taken, occupied map[int]bool) (moves map[int]int, waiting []int) {
	free := make([]int, 0, len(slots))
	for _, s := range slots {
		if !taken[s.No] {
			free = append(free, s.No)
		}
	}
	sort.Slice(free, func(i, j int) bool {
		if occupied[free[i]] != occupied[free[j]] {
			return !occupied[free[i]]
		}
		return free[i] < free[j]
	})
	moves = map[int]int{}
	for _, port := range ports {
		if len(free) == 0 {
			waiting = append(waiting, port)
			continue
		}
		moves[port] = free[0]
		free = free[1:]
	}
	return moves, waiting
}
