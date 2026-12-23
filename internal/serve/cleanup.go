package serve

import (
	"github.com/bugstan/wingrid/internal/cdpproxy"
	"github.com/bugstan/wingrid/internal/i18n"
	"github.com/bugstan/wingrid/internal/state"
)

// cleanupDecision serves both the display and auto-cleanup; when something blocks the cleanup it gives no misleading deadline.
func cleanupDecision(cfg state.CleanupConfig, in *state.Inst, a *state.Activity, recording bool, activity cdpproxy.ActivityView, now int64) (at int64, reason string) {
	switch {
	case in == nil:
		return 0, i18n.T("not managed by this serve", "不由当前服务管理")
	case activity.Retiring:
		return 0, i18n.T("being cleaned up", "正在清理")
	case in.Keep:
		return 0, i18n.T("kept until closed manually", "保留到手动关闭")
	case activity.Unavailable:
		return 0, i18n.T("the instance connection is unavailable", "实例连接不可用")
	case in.Peek:
		return 0, i18n.T("the user is viewing it", "用户正在查看")
	case recording:
		return 0, i18n.T("recording in progress", "正在录帧")
	case activity.Busy:
		return 0, i18n.T("request in progress", "请求执行中")
	case activity.LastRequestAt <= 0:
		return 0, i18n.T("time of the last request unknown", "请求时间未知")
	}
	at = activity.LastRequestAt + int64(cfg.Minutes)*60_000
	if cfg.Mode == "blank" {
		if a == nil || a.PID != in.PID || a.Created != in.Created || a.CheckedAt <= 0 || now-a.CheckedAt > 2*state.ActivityPollMS {
			return 0, i18n.T("waiting for a page sample", "等待页面采样")
		}
		if a.BlankSince <= 0 {
			return 0, i18n.T("the window is not a blank page", "窗口不是空白页")
		}
		at = max(at, a.BlankSince+int64(cfg.Minutes)*60_000)
	}
	if now >= at {
		return at, i18n.T("waiting for the cleanup check", "等待清理检查")
	}
	return at, i18n.T("waiting for the idle time to expire", "等待空闲到期")
}

func recordingInstance(st *state.State, in *state.Inst) bool {
	l := st.Locks["rec"]
	if in == nil || l == nil {
		return false
	}
	for _, h := range l.Holders {
		if h.PID == in.PID && h.Created == in.Created {
			return true
		}
	}
	return false
}
