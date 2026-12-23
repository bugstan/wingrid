// Package alloc plans the allocation of instances (pure logic): it decides whether a request can be satisfied by what
// the monitors can actually do (refresh rate, number of slots) and gives the waiting requests their allocation of this
// round in FIFO order.
//
// A request (Req) is for a single instance or for a group of N instances (which must be on the same monitor),
// optionally with a minimum refresh rate. Against starvation, a request that cannot be satisfied, at the head of the
// queue or behind it, reserves the slots that are free now on its target monitor and as many free ports. Later requests
// cannot use those slots, only others (for example an ordinary request on another monitor). So a group waiting for
// slots to become free one by one on its target monitor does not lose them to later single requests, and single
// requests are not blocked needlessly by a group (slots the group cannot use are allocated as usual).
package alloc

import (
	"fmt"
	"runtime"
	"sort"
	"strings"

	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/i18n"
)

// Need is what a request asks for: N instances (on the same monitor when N>1), on a monitor with a refresh rate of at
// least MinHz (0 for no requirement).
type Need struct {
	N     int
	MinHz float64
}

// Desc describes the requirements for people.
func (n Need) Desc() string {
	var parts []string
	if n.N > 1 {
		parts = append(parts, fmt.Sprintf(i18n.T("%d instances on the same monitor", "%d 个实例同屏"), n.N))
	} else {
		parts = append(parts, i18n.T("1 instance", "1 个实例"))
	}
	if n.MinHz > 0 {
		parts = append(parts, fmt.Sprintf(i18n.T("refresh rate ≥%s Hz", "刷新率 ≥%s Hz"), fmtHz(n.MinHz)))
	}
	return strings.Join(parts, i18n.T(", ", "、"))
}

// Monitor is what planning needs to know about a monitor. Slots is the number of slots that can be allocated (0 when
// yielded), AllSlots the number computed from the monitor. Yielded means no slots are allocated: explicitly yielded, or
// a primary monitor not opened by reclaim (yielded by default).
type Monitor struct {
	geom.Monitor
	Yielded  bool `json:"yielded,omitempty"`
	Slots    int  `json:"slots"`
	AllSlots int  `json:"allSlots"`
}

// Describe describes the current state of a monitor for people, in errors and status output, such as "Center · AOC
// M27Q100 (27", primary, DISPLAY5): 2560×1440, scale 100%, 120 Hz, NVIDIA, hdmi, primary monitor not open (4 slots)".
func Describe(m Monitor) string {
	var b strings.Builder
	sep := i18n.T(", ", "，")
	fmt.Fprintf(&b, i18n.T("%s: %d×%d, scale %d%%, ", "%s：%d×%d，缩放 %d%%，"), m.DisplayName(), m.Bounds.W, m.Bounds.H, int(m.Scale*100+0.5))
	if m.RefreshHz > 0 {
		fmt.Fprintf(&b, "%s Hz", fmtHz(m.RefreshHz))
	} else {
		b.WriteString(i18n.T("refresh rate unknown", "刷新率未知"))
	}
	if m.MaxRefreshHz > 0 && m.MaxRefreshHz > m.RefreshHz+geom.HzTolerance {
		fmt.Fprintf(&b, i18n.T(" (max %s Hz)", "（最高 %s Hz）"), fmtHz(m.MaxRefreshHz))
	}
	if m.Adapter != "" {
		b.WriteString(sep + m.Adapter)
	}
	if m.Output != "" {
		b.WriteString(sep + m.Output)
	}
	switch {
	case m.Yielded && m.Primary:
		fmt.Fprintf(&b, i18n.T(", primary monitor not open (%s)", "，主屏未开放（%s）"), slotCount(m.AllSlots))
	case m.Yielded:
		fmt.Fprintf(&b, i18n.T(", yielded (%s)", "，已让出（%s）"), slotCount(m.AllSlots))
	default:
		b.WriteString(sep + slotCount(m.Slots))
	}
	return b.String()
}

func slotCount(n int) string {
	if n == 1 {
		return i18n.T("1 slot", "1 格")
	}
	return fmt.Sprintf(i18n.T("%d slots", "%d 格"), n)
}

func fmtHz(hz float64) string {
	s := fmt.Sprintf("%.2f", hz)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	return s
}

// Check decides whether the connected monitors can satisfy the request (whatever is occupied now). It returns an empty
// string when they can, otherwise an error text with the current state and the next steps. ports is the size of the
// port pool (a group cannot have more instances than that).
func Check(n Need, mons []Monitor, ports int) string {
	if n.N < 1 {
		return i18n.T("the number of requested instances must be at least 1", "申请的实例数必须至少为 1")
	}
	if n.N > ports {
		return fmt.Sprintf(i18n.T("a group of %d instances exceeds the port pool limit of %d", "一组 %d 个实例超过端口池上限 %d"), n.N, ports)
	}
	total, maxOne := 0, 0
	// A primary monitor that is not open and yielded monitors have 0 Slots; slots of a development instance
	// (WINGRID_SLOTS) on the primary monitor are usable as usual (it is not yielded by default then)
	for _, m := range mons {
		if geom.MeetsHz(m.RefreshHz, n.MinHz) {
			total += m.Slots
			maxOne = max(maxOne, m.Slots)
		}
	}
	if maxOne >= n.N {
		return ""
	}
	var cur []string
	for _, m := range mons {
		cur = append(cur, Describe(m))
	}
	var next, primary []string
	for _, m := range mons {
		hzOK := geom.MeetsHz(m.RefreshHz, n.MinHz)
		canRaise := m.MaxRefreshHz == 0 || geom.MeetsHz(m.MaxRefreshHz, n.MinHz)
		if m.Primary && m.Yielded {
			// A primary monitor that is not open is left to the user by default: suggest it only as the last option,
			// when opening it would be enough. When its refresh rate is too low it must be known that it can be raised
			// (a known maximum that meets the requirement); then suggest opening it and raising the rate (no guessing
			// with an unknown maximum, to avoid changing the user's primary monitor for nothing)
			if m.AllSlots >= n.N && (hzOK || m.MaxRefreshHz > 0 && canRaise) {
				where := m.Device
				if m.Position != "" {
					where = m.Position + i18n.T(", ", "，") + m.Device
				}
				raise := ""
				if !hzOK {
					raise = fmt.Sprintf(i18n.T(" and raise its refresh rate to %s Hz or higher (%s)", "并把它的刷新率调到 %s Hz 或以上（%s）"), fmtHz(n.MinHz), displaySettings())
				}
				primary = append(primary, fmt.Sprintf(i18n.T("open the primary monitor (%s)%s: wingrid reclaim -monitor primary%s (the primary monitor is left to you by default)", "开放主屏（%s）%s：wingrid reclaim -monitor 主屏%s（主屏默认留给用户）"), where, raise, orTray()))
			}
			continue
		}
		slots := m.Slots
		if m.Yielded {
			slots = m.AllSlots
		}
		switch {
		case !hzOK && slots >= n.N && canRaise:
			next = append(next, fmt.Sprintf(i18n.T("raise the refresh rate of %s to %s Hz or higher (%s)", "把%s的刷新率调到 %s Hz 或以上（%s）"), m.Ref(), fmtHz(n.MinHz), displaySettings()))
		case !hzOK && slots >= n.N:
			next = append(next, fmt.Sprintf(i18n.T("%s supports at most %s Hz at its current resolution, below the requirement", "%s当前分辨率最高只支持 %s Hz，达不到要求"), m.Ref(), fmtHz(m.MaxRefreshHz)))
		case hzOK && m.Yielded && m.AllSlots >= n.N:
			next = append(next, fmt.Sprintf(i18n.T("reclaim the yielded monitor %s (wingrid reclaim -monitor %s%s)", "收回已让出的%s（wingrid reclaim -monitor %s%s）"), m.Ref(), m.Device, orTray()))
		}
	}
	next = append(next, primary...)
	if n.MinHz > 0 {
		next = append(next, i18n.T("or lower the minimum refresh rate (-min-refresh-hz)", "或降低最低刷新率要求（-min-refresh-hz）"))
	}
	if n.N > 1 && maxSlots(mons) < n.N {
		next = append(next, fmt.Sprintf(i18n.T("no single monitor has more than %d slots, too few for %d instances on the same monitor: use fewer instances per group", "单块屏最多 %d 格，装不下同屏 %d 个实例：减少同组实例数"), maxSlots(mons), n.N))
	}
	if len(next) == 0 {
		next = append(next, i18n.T("connect a monitor that meets the requirements", "接入满足要求的显示器"))
	}
	return fmt.Sprintf(i18n.T("no connected monitor can satisfy the request (%s). Monitors: %s. Next steps: %s", "没有已连接的显示器能满足申请（%s）。现有显示器：%s。下一步：%s。"),
		n.Desc(), strings.Join(cur, i18n.T("; ", "；")), strings.Join(next, i18n.T("; ", "；")))
}

func maxSlots(mons []Monitor) int {
	n := 0
	for _, m := range mons {
		n = max(n, m.AllSlots)
	}
	return n
}

// Req is a waiting request. Ready is false while the members of the group have not all arrived: it keeps its place in
// the queue, but gets no allocation and reserves nothing in this round. Target is the monitor where slots were reserved
// for it in the last round (from Plan.Targets; empty for none).
type Req struct {
	ID     uint64
	Need   Need
	Ready  bool
	Target string
}

// Plan is the result of a round: Grants holds the allocations of this round (by request ID, slots in order of
// priority), Waiting the requests that still have to wait and why, Targets the monitors where slots were reserved in
// this round (passed back as Req.Target in the next one).
type Plan struct {
	Grants  map[uint64][]geom.Slot
	Waiting map[uint64]string
	Targets map[uint64]string
}

// Schedule plans the allocations of a round in FIFO order. free holds the slots that are free now (already in order of
// priority: those not covered by an ordinary window first), mons the current state of the monitors (for the refresh
// rate), freePorts the number of free ports.
func Schedule(queue []Req, free []geom.Slot, mons []Monitor, freePorts int) Plan {
	hz := map[string]float64{}
	usable := map[string]int{}
	for _, m := range mons {
		hz[m.Device] = m.RefreshHz
		usable[m.Device] = m.Slots
	}
	p := Plan{Grants: map[uint64][]geom.Slot{}, Waiting: map[uint64]string{}, Targets: map[uint64]string{}}
	avail := append([]geom.Slot(nil), free...)
	ports := freePorts
	take := func(nos map[int]bool) {
		out := avail[:0:0]
		for _, s := range avail {
			if !nos[s.No] {
				out = append(out, s)
			}
		}
		avail = out
	}
	for _, r := range queue {
		if !r.Ready {
			p.Waiting[r.ID] = i18n.T("waiting for the other members of the group to request", "等同组其他成员提出申请")
			continue
		}
		// Collect the free slots with a sufficient refresh rate by monitor (in order of first appearance in avail)
		var order []string
		byDev := map[string][]geom.Slot{}
		for _, s := range avail {
			if !geom.MeetsHz(hz[s.Device], r.Need.MinHz) {
				continue
			}
			if _, ok := byDev[s.Device]; !ok {
				order = append(order, s.Device)
			}
			byDev[s.Device] = append(byDev[s.Device], s)
		}
		var got []geom.Slot
		if ports >= r.Need.N {
			if r.Need.N == 1 {
				// A single request takes the first suitable free slot (keeping the order of priority)
				for _, s := range avail {
					if geom.MeetsHz(hz[s.Device], r.Need.MinHz) {
						got = []geom.Slot{s}
						break
					}
				}
			} else {
				for _, d := range order {
					if len(byDev[d]) >= r.Need.N {
						got = byDev[d][:r.Need.N]
						break
					}
				}
			}
		}
		if got != nil {
			p.Grants[r.ID] = got
			nos := map[int]bool{}
			for _, s := range got {
				nos[s.No] = true
			}
			take(nos)
			ports -= r.Need.N
			continue
		}
		// Cannot be allocated: reserve the slots free now on the target monitor and ports for this request, so that
		// later requests cannot take them. The target is, among the monitors with a sufficient refresh rate and at
		// least N usable slots in total, the one with the most free slots now (a monitor with too few slots in total
		// can never hold the group, so no slots are held there). On a tie with the target of the last round that one is
		// kept. Otherwise the target would switch back and forth with the order in which slots become free, and later
		// requests would take the slots already reserved.
		target := ""
		for _, d := range order {
			if usable[d] < r.Need.N {
				continue
			}
			if target == "" || len(byDev[d]) > len(byDev[target]) || len(byDev[d]) == len(byDev[target]) && d == r.Target {
				target = d
			}
		}
		reason := ""
		switch {
		case ports < r.Need.N && target != "" && len(byDev[target]) >= r.Need.N:
			reason = fmt.Sprintf(i18n.T("not enough ports (%d free, %d needed)", "端口不足（空闲 %d 个，需要 %d 个）"), ports, r.Need.N)
		case target == "":
			reason = i18n.T("no free slot on the monitors that meet the requirements", "满足要求的显示器上没有空格子")
		default:
			reason = fmt.Sprintf(i18n.T("waiting for free slots on %s (%d free, %d needed)", "等 %s 空出格子（现空 %d 格，需要 %d 格）"), target, len(byDev[target]), r.Need.N)
		}
		p.Waiting[r.ID] = reason
		if target != "" {
			p.Targets[r.ID] = target
			nos := map[int]bool{}
			for i, s := range byDev[target] {
				if i < r.Need.N {
					nos[s.No] = true
				}
			}
			take(nos)
			// Ports are reserved only with a target monitor, and only one for each reserved free slot (a request with
			// no free slot to wait for does not keep later ones from using ports): the slots still missing on the
			// target become free only when instances there exit, which also frees their ports. Holding ports early
			// would needlessly block later requests that have free slots elsewhere
			ports -= min(ports, len(nos))
		}
	}
	return p
}

// MonitorsOf combines the monitors, all slots and the usable slots (without yielded monitors) into the monitor state
// used for planning (sorted by device name).
func MonitorsOf(mons []geom.Monitor, all, usable []geom.Slot, yielded []string) []Monitor {
	out := make([]Monitor, 0, len(mons))
	for _, m := range mons {
		x := Monitor{Monitor: m}
		for _, y := range yielded {
			if y == m.Device {
				x.Yielded = true
			}
		}
		for _, s := range all {
			if s.Device == m.Device {
				x.AllSlots++
			}
		}
		for _, s := range usable {
			if s.Device == m.Device {
				x.Slots++
			}
		}
		out = append(out, x)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Device < out[j].Device })
	return out
}

// displaySettings is where the user changes the refresh rate.
func displaySettings() string {
	if runtime.GOOS == "darwin" {
		return i18n.T("System Settings → Displays", "系统设置 → 显示器")
	}
	return i18n.T("Settings → System → Display → Advanced display", "设置 → 系统 → 屏幕 → 高级显示")
}

// orTray is the other way to open or reclaim a monitor.
func orTray() string {
	if runtime.GOOS == "darwin" {
		return i18n.T(", or menu bar icon → Monitors", "，或菜单栏图标 → 显示器")
	}
	return i18n.T(", or tray → Monitors", "，或托盘 → 显示器")
}
