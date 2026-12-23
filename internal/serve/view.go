package serve

// Platform-independent views: the structures and readable text of /status, the texts of confirmation dialogs, the output of env.

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/bugstan/wingrid/internal/alloc"
	"github.com/bugstan/wingrid/internal/api"
	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/i18n"
	"github.com/bugstan/wingrid/internal/lease"
	"github.com/bugstan/wingrid/internal/state"
	"github.com/bugstan/wingrid/internal/winmgr"
)

// WinView is one window (/windows and the window lists of instances).
type WinView struct {
	HWND      string    `json:"hwnd"`
	PID       uint32    `json:"pid"`
	Process   string    `json:"process"`
	Title     string    `json:"title"`
	Class     string    `json:"class"`
	Rect      geom.Rect `json:"rect"` // visible frame
	Monitor   string    `json:"monitor,omitempty"`
	Minimized bool      `json:"minimized,omitempty"`
	Maximized bool      `json:"maximized,omitempty"`
	Slot      int       `json:"slot,omitempty"`  // current slot (largest overlap, above the threshold)
	Slots     []int     `json:"slots,omitempty"` // all slots it occupies
	Port      int       `json:"port,omitempty"`  // port, for an instance window
	Excluded  string    `json:"excluded,omitempty"`
}

// InstView is one instance (/status and /instances).
type InstView struct {
	LastRequestAt int64       `json:"lastRequestAt"`
	CleanupAt     int64       `json:"cleanupAt"`
	CleanupReason string      `json:"cleanupReason"`
	Keep          bool        `json:"keep"`
	created       int64       // process creation time that belongs to this idle decision, so that a reap plan can verify the identity
	Port          int         `json:"port"`
	PID           uint32      `json:"pid"`
	Mode          string      `json:"mode"` // pipe
	UserDir       string      `json:"userDataDir"`
	Listening     bool        `json:"listening"` // the public port (proxy) responds
	StartedAt     int64       `json:"startedAt"` // process start time (Unix milliseconds)
	IdleMS        int64       `json:"idleMs"`    // how long all tabs have been blank pages, in milliseconds
	Pages         int         `json:"pages"`
	LastChange    int64       `json:"lastChange,omitempty"`
	Windows       []WinView   `json:"windows"`
	Reg           *state.Inst `json:"registration,omitempty"` // registration (absent for an unregistered instance)
	Lease         *lease.View `json:"lease,omitempty"`        // lease state of a service lease instance (without the lease ID)
	Flags         []string    `json:"flags"`                  // problem flags, see flagText

	// PagesCheckedAt is the time of the last page sample (Unix milliseconds). Compared with lastRequestAt it tells whether idleMs / pages were sampled after the last request (to judge before a recording whether other instances are quiet)
	PagesCheckedAt int64 `json:"pagesCheckedAt,omitempty"`
	// Linked: this serve holds the instance's CDP pipe (false: an adopted instance without a connection, whose pages are not sampled and whose request times are unknown)
	Linked bool `json:"linked"`
}

// ServeView describes serve itself.
type ServeView struct {
	PID       uint32              `json:"pid"`
	StartedAt int64               `json:"startedAt"`
	Build     string              `json:"build"`
	Chain     []winmgr.ChainEntry `json:"parentChain"` // chain of parent processes (to verify how serve was started and that it is detached from the foreground program)
}

// StatusView is /status.
type StatusView struct {
	Cleanup   state.CleanupConfig         `json:"cleanup"`
	Slots     []winmgr.SlotStatus         `json:"slots"`
	Instances []InstView                  `json:"instances"`
	Locks     map[string]*state.LockState `json:"locks"`
	Monitors  []alloc.Monitor             `json:"monitors"`        // current monitors (refresh rate, adapter, output type, number of slots)
	Queue     []QueueView                 `json:"queue,omitempty"` // waiting requests (FIFO)
	// SlotWait lists every waiting requester (by owner; a caller that is finishing can check whether it is still waiting for an instance), expanded from Queue
	SlotWait    []state.Holder `json:"slotWait,omitempty"`
	Yielded     []string       `json:"yielded,omitempty"` // monitors that get no slots allocated: explicitly yielded ones plus a primary monitor not opened with reclaim
	Evacuating  []int          `json:"evacuating,omitempty"`
	LastVersion string         `json:"lastVersion,omitempty"`
	Serve       *ServeView     `json:"serve,omitempty"`
	Notes       []string       `json:"notes"`
	Notices     []string       `json:"notices,omitempty"` // recent notices
	Session     *api.Session   `json:"session,omitempty"` // live session state (session locked, screen off); absent if the system event listener did not start
}

// EventsView is the result of /events: the events of the instance after since, whether a recording is invalid (moved), and the monitor and session state at the time of the query.
type EventsView struct {
	Port           int           `json:"port"`
	Since          int64         `json:"since"`
	Events         []state.Event `json:"events"`
	Moved          bool          `json:"moved"`
	ServeStartedAt int64         `json:"serveStartedAt"`
	Display        *api.Display  `json:"display"`           // current monitor (sampled now); fetching it before and after a recording reveals changed settings or a move to another monitor
	Session        *api.Session  `json:"session,omitempty"` // session state at the time of the query
}

// NewEventsView builds the /events result. moved is true if the window was touched (state.WindowMoved) or the session is still locked / the screen off at the time of the query (if it was already locked before the recording started, the instance has no lock event).
func NewEventsView(port int, since int64, evs []state.Event, serveStartedAt int64, display *api.Display, sess *api.Session) EventsView {
	moved := state.WindowMoved(evs) || sess != nil && (sess.Locked || sess.ScreenOff)
	return EventsView{Port: port, Since: since, Events: evs, Moved: moved, ServeStartedAt: serveStartedAt, Display: display, Session: sess}
}

// Readable texts of the problem flags.
var flagText = map[string]i18n.Text{
	"unregistered":  i18n.Text{En: "unregistered (not started by this serve)", Zh: "未登记（不是经本 serve 启动的）"},
	"not-listening": i18n.Text{En: "port not responding", Zh: "端口无响应"},
	"no-window":     i18n.Text{En: "no window", Zh: "没有窗口"},
	"minimized":     i18n.Text{En: "minimized", Zh: "最小化"},
	"maximized":     i18n.Text{En: "maximized", Zh: "最大化"},
	"outside-slots": i18n.Text{En: "window outside all slots", Zh: "窗口不在任何格子"},
	"hold":          i18n.Text{En: "auto-restore paused", Zh: "暂停自动归位"},
	"idle":          i18n.Text{En: "idle", Zh: "空闲"},
	"orphan":        i18n.Text{En: "orphan (serve has no connection to it), will be reaped", Zh: "无主（serve 没有与它的连接），将回收"},
}

// StatusText renders /status as readable text (for status -text).
func StatusText(st StatusView) string {
	var b strings.Builder
	for _, m := range st.Monitors {
		b.WriteString(i18n.T("Monitor ", "显示器 ") + alloc.Describe(m) + "\n")
	}
	primary := map[string]bool{}
	where := map[string]string{} // device name -> "Right DISPLAY1" (if it has a position name)
	for _, m := range st.Monitors {
		primary[m.Device] = m.Primary
		if m.Position != "" {
			where[m.Device] = m.Position + " " + m.Device
		}
	}
	for _, sl := range st.Slots {
		mon := where[sl.Device]
		if mon == "" {
			mon = sl.Device
		}
		fmt.Fprintf(&b, i18n.T("Slot %d  %s  position %d,%d  size %dx%d (logical %dx%d, viewport about %dx%d)  ", "格子 %d  %s  位置 %d,%d  大小 %dx%d（逻辑 %dx%d，视口约 %dx%d）  "), sl.No, mon, sl.Rect.X, sl.Rect.Y, sl.Rect.W, sl.Rect.H,
			sl.Logical.W, sl.Logical.H, sl.Viewport.W, sl.Viewport.H)
		switch {
		case sl.Yielded && primary[sl.Device]:
			b.WriteString(i18n.T("primary monitor not open\n", "主屏未开放\n"))
			continue
		case sl.Yielded:
			b.WriteString(i18n.T("yielded\n", "已让出\n"))
			continue
		case sl.Free && len(sl.Occupants) == 0:
			b.WriteString(i18n.T("free\n", "空闲\n"))
			continue
		}
		var who []string
		for _, o := range sl.Occupants {
			if o.Port != 0 {
				who = append(who, fmt.Sprintf(i18n.T("Chrome instance %d", "Chrome 实例 %d"), o.Port))
			} else {
				who = append(who, fmt.Sprintf(i18n.T("%s \"%s\"", "%s「%s」"), o.Process, state.Truncate(o.Title, 24)))
			}
		}
		if sl.Free {
			b.WriteString(i18n.T("available (ordinary windows may be covered): ", "可用（普通窗口可覆盖）："))
		} else {
			b.WriteString(i18n.T("occupied: ", "占用："))
		}
		b.WriteString(strings.Join(who, i18n.T(", ", "、")) + "\n")
	}
	for _, in := range st.Instances {
		fmt.Fprintf(&b, i18n.T("Port %d  PID %d  %s  started %s", "端口 %d  PID %d  %s  启动 %s"), in.Port, in.PID, modeText(in.Mode), time.UnixMilli(in.StartedAt).Format("01-02 15:04"))
		if in.Reg != nil {
			fmt.Fprintf(&b, i18n.T("  owner %s  registered slot %d", "  使用者 %s  登记格子 %d"), in.Reg.Owner, in.Reg.Slot)
			if in.Reg.Version != "" {
				fmt.Fprintf(&b, "  %s", in.Reg.Version)
			}
		}
		if len(in.Windows) > 0 && in.Windows[0].Slot != 0 && !in.Windows[0].Minimized {
			fmt.Fprintf(&b, i18n.T("  window in slot %d", "  窗口在格子 %d"), in.Windows[0].Slot)
		}
		if in.Reg != nil && len(in.Reg.CDP) > 0 {
			var ks []string
			for k, n := range in.Reg.CDP {
				ks = append(ks, fmt.Sprintf("%s×%d", k, n))
			}
			sort.Strings(ks)
			b.WriteString(i18n.T("  proxy records ", "  代理记录 ") + strings.Join(ks, " "))
		}
		for _, f := range in.Flags {
			if f == "idle" {
				fmt.Fprintf(&b, i18n.T("  [idle %s]", "  [空闲 %s]"), state.DurText(in.IdleMS))
				continue
			}
			b.WriteString("  [" + flagText[f].String() + "]")
		}
		b.WriteString("\n")
	}
	for _, n := range state.ShownLocks(st.Locks) {
		fmt.Fprintf(&b, i18n.T("Lock %-5s %s\n", "锁 %-5s %s\n"), n, state.HolderText(st.Locks[n]))
	}
	for _, q := range st.Queue {
		b.WriteString(QueueText(q) + "\n")
	}
	if len(st.Yielded) > 0 {
		names := make([]string, 0, len(st.Yielded))
		for _, d := range st.Yielded {
			name := d
			for _, m := range st.Monitors {
				if m.Device == d {
					name = m.DisplayName()
				}
			}
			names = append(names, name)
		}
		fmt.Fprintf(&b, i18n.T("Monitors without slot allocation (yielded / primary monitor not open): %s\n", "不分配格子的显示器（已让出 / 主屏未开放）：%s\n"), strings.Join(names, i18n.T("; ", "、")))
	}
	if len(st.Evacuating) > 0 {
		fmt.Fprintf(&b, i18n.T("Instances waiting for a free slot to move to: %v\n", "等空格子搬迁的实例：%v\n"), st.Evacuating)
	}
	if st.LastVersion != "" {
		fmt.Fprintf(&b, i18n.T("Last seen Chrome version: %s\n", "上次见到的 Chrome 版本：%s\n"), st.LastVersion)
	}
	if st.Serve != nil {
		fmt.Fprintf(&b, i18n.T("serve is running (PID %d, up %s)\n", "serve 运行中（PID %d，已运行 %s）\n"), st.Serve.PID, state.DurText(time.Now().UnixMilli()-st.Serve.StartedAt))
	} else {
		b.WriteString(i18n.T("serve is not running (the above was queried locally)\n", "serve 没有运行（以上为本地查询）\n"))
	}
	if sess := st.Session; sess != nil && (sess.Locked || sess.ScreenOff) {
		var parts []string
		if sess.Locked {
			parts = append(parts, i18n.T("locked", "锁屏"))
		}
		if sess.ScreenOff {
			parts = append(parts, i18n.T("screen off", "显示器关闭"))
		}
		fmt.Fprintf(&b, i18n.T("Session: %s (recording timing is invalid now)\n", "会话：%s（此时录帧时序无效）\n"), strings.Join(parts, i18n.T(", ", "、")))
	}
	for _, n := range st.Notes {
		b.WriteString(i18n.T("Note: ", "说明：") + n + "\n")
	}
	return b.String()
}

func modeText(m string) string {
	switch m {
	case "pipe":
		return i18n.T("pipe + proxy", "管道 + 代理")
	}
	return m
}

// ReapDetails lists the instances in the confirmation dialog for cleaning up leftover instances.
func ReapDetails(picks []state.ReapPick) []string {
	var out []string
	for _, p := range picks {
		out = append(out, fmt.Sprintf(i18n.T("Port %d: %s", "端口 %d：%s"), p.Port, p.Reason))
	}
	return out
}

// QuitDetails lists the instances still running in the confirmation dialog for exiting wingrid.
func QuitDetails(insts []*state.Inst) []string {
	var out []string
	for _, in := range insts {
		out = append(out, state.InstLabel(in))
	}
	return out
}

// LeaseEnvText prints the instance data held by a task; the token only appears in the response to the requester.
func LeaseEnvText(port int, token string) string {
	return fmt.Sprintf("export WINGRID_CDP_URL='http://127.0.0.1:%d/%s'\nexport WINGRID_PORT=%d\nexport WINGRID_TOKEN='%s'\n", port, token, port, token)
}
