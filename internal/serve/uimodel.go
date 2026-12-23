package serve

// Conversion from the state to the model of the tray UI (internal/ui.Snapshot); pure logic.

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/i18n"
	"github.com/bugstan/wingrid/internal/state"
	"github.com/bugstan/wingrid/internal/ui"
)

// UISnapshot builds the data of the tray's popup panel and menu from the /status view (all monitors of st.Monitors, including the primary one).
func UISnapshot(st StatusView, now time.Time) ui.Snapshot {
	insts := map[int]InstView{}
	for _, in := range st.Instances {
		insts[in.Port] = in
	}
	cfg := st.Cleanup
	out := ui.Snapshot{CleanupMode: cfg.Mode, CleanupMinutes: cfg.Minutes}
	for _, m := range st.Monitors {
		sv := ui.ScreenView{Device: m.Device, Rect: m.Work, Caption: screenCaption(m.Monitor),
			Name: m.DisplayName(), Primary: m.Primary, Yielded: m.Yielded, Bounds: m.Bounds, SizeInch: m.SizeInch}
		if m.IdentityKnown() {
			sv.Key = m.PrimaryKey()
		}
		out.Screens = append(out.Screens, sv)
	}
	// Waiting requests follow the recent notices (the popup panel only shows the last 3 entries), so it is visible who is waiting and for what
	out.Notices = append(out.Notices, st.Notices...)
	for _, q := range st.Queue {
		out.Notices = append(out.Notices, QueueText(q))
	}
	if st.Serve != nil {
		out.ServeUptime = now.Sub(time.UnixMilli(st.Serve.StartedAt))
	}
	for _, sl := range st.Slots {
		v := ui.SlotView{No: sl.No, Monitor: sl.Device, Rect: sl.Rect, Kind: ui.KindFree}
		kind := ""
		for _, o := range sl.Occupants {
			if o.Port == 0 {
				continue
			}
			in := insts[o.Port]
			switch {
			case slices.Contains(in.Flags, "hold"):
				kind = ui.KindHold
			case instBad(in):
				kind = ui.KindBad
			default:
				kind = ui.KindInstance
			}
			break
		}
		switch {
		case kind != "":
			// On a yielded or unopened monitor, instances that could not be moved and wait in place are still marked, so that the diagram matches the instance windows on the screen
			v.Kind = kind
		case sl.Yielded:
			v.Kind = ui.KindYielded
		case !sl.Free:
			v.Kind = ui.KindUser
		}
		out.Slots = append(out.Slots, v)
	}
	for _, in := range st.Instances {
		v := ui.InstView{Port: in.Port, Owner: i18n.T("Unregistered", "未登记"), Status: instStatus(in), Idle: time.Duration(in.IdleMS) * time.Millisecond,
			Hold: slices.Contains(in.Flags, "hold"), Keep: in.Keep,
			LastRequest: i18n.T("Last request: unknown", "最后请求：未知"), CleanupStatus: i18n.T("Auto-cleanup: ", "自动清理：") + in.CleanupReason}
		if in.LastRequestAt > 0 {
			v.LastRequest = i18n.T("Last request: ", "最后请求：") + uiTime(in.LastRequestAt, now)
		}
		if in.CleanupAt > 0 {
			v.CleanupStatus = fmt.Sprintf(i18n.T("Auto-cleanup at %s or later", "最早 %s 回收"), uiTime(in.CleanupAt, now))
			if in.CleanupAt <= now.UnixMilli() {
				v.CleanupStatus = i18n.T("Auto-cleanup due, waiting for the next check", "已到回收时间，等待巡检")
			}
		} else if in.CleanupReason == "" {
			v.CleanupStatus = i18n.T("Auto-cleanup: waiting for a status check", "自动清理：等待状态检查")
		}
		if in.StartedAt > 0 {
			v.Uptime = now.Sub(time.UnixMilli(in.StartedAt))
		}
		if in.Reg != nil {
			v.Owner, v.Version, v.Slot = in.Reg.Owner, in.Reg.Version, in.Reg.Slot
		}
		if len(in.Windows) > 0 && in.Windows[0].Slot != 0 {
			v.Slot = in.Windows[0].Slot
		}
		out.Instances = append(out.Instances, v)
	}
	for _, name := range state.ShownLocks(st.Locks) {
		lv := ui.LockView{Name: name}
		if ls := st.Locks[name]; ls != nil {
			for i, h := range ls.Holders {
				if i > 0 {
					lv.Holder += ", "
				}
				lv.Holder += fmt.Sprintf("%d %s", h.Port, h.Owner)
			}
			lv.Queue = len(ls.Queue)
		}
		out.Locks = append(out.Locks, lv)
	}
	return out
}

// screenCaption is the label below each monitor in the slot diagram of the tray: position + model + refresh rate, such as "Center · AOC M27Q100 · 120 Hz";
// a missing model is left out.
func screenCaption(m geom.Monitor) string {
	parts := []string{m.Position}
	if md := m.Model(); md != "" {
		parts = append(parts, md)
	}
	return strings.Join(append(parts, fmt.Sprintf(i18n.T("%s Hz", "%sHz"), hzText(m.RefreshHz))), " · ")
}

// instBad reports whether an instance has a problem (pipe broken, port not responding, no window).
func instBad(in InstView) bool {
	for _, f := range []string{"orphan", "not-listening", "no-window"} {
		if slices.Contains(in.Flags, f) {
			return true
		}
	}
	return false
}

// instStatus is the status text of an instance (ui.Palette.StatusColor picks the color by keywords in it).
func instStatus(in InstView) string {
	switch {
	case instBad(in):
		if slices.Contains(in.Flags, "orphan") {
			return i18n.T("Error: pipe broken", "异常：管道已断")
		}
		return i18n.T("Error: not responding", "异常：无响应")
	case in.Reg != nil && in.Reg.Peek:
		return i18n.T("Viewed in the foreground", "前台查看中")
	case slices.Contains(in.Flags, "idle"):
		return i18n.T("Idle ", "空闲 ") + state.DurText(in.IdleMS)
	case in.Reg == nil:
		return i18n.T("Unregistered (running)", "未登记（运行）")
	}
	return i18n.T("Running", "运行")
}

// uiTime uses the local time zone; the date is left out for today and kept for other days to avoid misreading.
func uiTime(ms int64, now time.Time) string {
	at := time.UnixMilli(ms).In(now.Location())
	if at.Format("2006-01-02") == now.Format("2006-01-02") {
		return at.Format("15:04:05")
	}
	return at.Format("01-02 15:04:05")
}

// YieldFailNotice is the title and text of the notification when yield / reclaim (including opening the primary monitor) from the tray's monitor menu fails; the text has the monitor and the error of setYield.
func YieldFailNotice(monitor string, yield bool, err error) (title, text string) {
	if dev, _, ok := strings.Cut(monitor, "@"); ok {
		monitor = dev // the tray menu sends the identity key; the notification only shows the device name
	}
	if yield {
		return i18n.T("Could not yield the monitor", "让出显示器失败"), fmt.Sprintf(i18n.T("Could not yield %s: %v", "让出 %s 失败：%v"), monitor, err)
	}
	return i18n.T("Could not reclaim / open the monitor", "收回 / 开放显示器失败"), fmt.Sprintf(i18n.T("Could not reclaim / open %s: %v", "收回 / 开放 %s 失败：%v"), monitor, err)
}
