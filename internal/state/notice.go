package state

// Texts shared by notifications and the UI: instance labels, lock holders, notifications, window names, version changes.

import (
	"fmt"
	"strings"

	"github.com/bugstan/wingrid/internal/i18n"
)

func ownerOr(in *Inst) string {
	if in.Owner != "" {
		return in.Owner
	}
	return "?"
}

// InstLabel is the title of an instance submenu: "Slot N owner port".
func InstLabel(in *Inst) string {
	slot := i18n.T("Slot ?", "格子?")
	if in.Slot > 0 {
		slot = fmt.Sprintf(i18n.T("Slot %d", "格子%d"), in.Slot)
	}
	return fmt.Sprintf("%s %s %d", slot, ownerOr(in), in.Port)
}

func HolderText(ls *LockState) string {
	if ls == nil || len(ls.Holders) == 0 {
		return i18n.T("free", "空闲")
	}
	t := ""
	for _, h := range ls.Holders {
		if t != "" {
			t += ", "
		}
		t += fmt.Sprintf("%d %s", h.Port, h.Owner)
	}
	if n := len(ls.Queue); n > 0 {
		t += fmt.Sprintf(i18n.T(" (%d waiting)", "（排队 %d）"), n)
	}
	return t
}

// Truncate cuts s to n characters, ending in an ellipsis when it was longer.
func Truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

func NoticeGPU(port int, detail string) Notice {
	return Notice{Title: i18n.T("Chrome instance is not using the GPU", "Chrome 实例没有用上 GPU"),
		Text: Truncate(fmt.Sprintf(i18n.T("Port %d uses software rendering (%s); the instance was closed.", "端口 %d 走软件渲染（%s），已关闭该实例。"), port, detail), 250)}
}

func NoticeCrashed(in *Inst) Notice {
	return Notice{Title: i18n.T("Chrome instance exited unexpectedly", "Chrome 实例意外退出"),
		Text: fmt.Sprintf(i18n.T("%s: the process was not ended by stop / close / reap. Its registration was removed and its slot is free.", "%s 的进程不是由 stop / close / reap 结束的，已清除登记、腾出格子。"), InstLabel(in))}
}

// VersionChange compares the last recorded Chrome version with the current one; the first record (last is empty) or the
// same version is not a change.
func VersionChange(last, cur string) (bool, string) {
	if last == "" || cur == "" || last == cur {
		return false, ""
	}
	return true, fmt.Sprintf(i18n.T("Chrome was upgraded from %s to %s; reference screenshots and measured timings may need to be checked again", "Chrome 已从 %s 升级到 %s，参考截图和已测时序可能需要复测"),
		strings.TrimPrefix(last, "Chrome/"), strings.TrimPrefix(cur, "Chrome/"))
}

// NoticeVersion is the notification for a changed Chrome version.
func NoticeVersion(msg string) Notice {
	return Notice{Title: i18n.T("Chrome instance version changed", "Chrome 实例版本变化"), Text: msg}
}

// WindowTitle is the name of an instance window (--window-name, shown in the taskbar and Alt+Tab): only the owner, or
// "Instance <port>" without --owner. The slot number is shown only by list and the tray, so that moving to another slot
// does not change the window text.
func WindowTitle(label string, port int) string {
	if label == "" {
		return fmt.Sprintf(i18n.T("Instance %d", "实例 %d"), port)
	}
	return label
}

// NoticeForeground is the fifth notification: an instance window became the foreground window.
func NoticeForeground(in *Inst) Notice {
	return Notice{Title: i18n.T("Instance window became the foreground window", "实例窗口成为前台"),
		Text: fmt.Sprintf(i18n.T("The instance window of %s was activated as the foreground window (possibly by a page or script). Check whether your input was interrupted.", "%s 的实例窗口被激活成了前台窗口（可能是页面或脚本所致），请检查输入是否被打断。"), InstLabel(in))}
}
