package serve

// Value ranges of control API requests (platform-independent; the numbers match the constants in testdata/http-contract.json, see limits_test.go).

import (
	"net/http"
	"strings"
	"time"

	"github.com/bugstan/wingrid/internal/alloc"
	"github.com/bugstan/wingrid/internal/api"
	"github.com/bugstan/wingrid/internal/i18n"
	"github.com/bugstan/wingrid/internal/state"
)

const (
	startWaitDefault  = 300 * time.Second // when waitSec of /start is 0
	lockWaitDefault   = 600 * time.Second // when waitSec of /lock is 0
	waitMaxSec        = 3600              // upper limit of waitSec (/start, /lock)
	stopTimeoutMaxSec = 60                // upper limit of timeoutSec of /stop (0 means lease.DefaultTimeout, 10 seconds)
	groupNameMaxBytes = 64
)

// waitOf turns waitSec into a waiting time: 0 to 3600, where 0 means the default; out of range is a 400.
func waitOf(sec int, def time.Duration) (time.Duration, error) {
	if sec < 0 || sec > waitMaxSec {
		return 0, api.BadRequest(i18n.T("waitSec %d is out of range (0 to %d)", "waitSec %d 超出范围（0～%d）"), sec, waitMaxSec)
	}
	if sec == 0 {
		return def, nil
	}
	return time.Duration(sec) * time.Second, nil
}

// validStart validates /start (400): waitSec 0 to 3600; slot cannot be combined with group or lease; lease requires owner; for the group parameters see validNeed.
// It returns the time to wait in the queue and the allocation need.
func validStart(r api.StartReq) (time.Duration, alloc.Need, error) {
	wait, err := waitOf(r.WaitSec, startWaitDefault)
	if err != nil {
		return 0, alloc.Need{}, err
	}
	if r.Slot != 0 && (r.Group != "" || r.Lease != nil) {
		return 0, alloc.Need{}, api.BadRequest("%s", i18n.T("a fixed slot (slot) cannot be combined with a group request (group) or a service lease (lease)", "指定格子（slot）不能与组申请（group）或服务租约（lease）同用"))
	}
	if r.Lease != nil && r.Owner == "" {
		return 0, alloc.Need{}, api.BadRequest("%s", i18n.T("a service lease requires owner", "申请服务租约须带 owner"))
	}
	need, err := validNeed(r.Group, r.GroupSize, r.MinRefreshHz)
	if err != nil {
		return 0, alloc.Need{}, api.BadRequest("%v", err)
	}
	return wait, need, nil
}

// validLock validates /lock (400): the lock name is rec or a custom name; units is 0 to the recording capacity for rec (0 takes the whole pool) and 0 to 1 for other locks; waitSec 0 to 3600.
// It returns the normalized lock name, the capacity and the waiting time.
func validLock(r api.LockReq, recCapacity int) (string, int, time.Duration, error) {
	name, err := state.LockName(r.Name)
	if err != nil {
		return "", 0, 0, api.BadRequest("%v", err)
	}
	capacity := 1
	if name == "rec" {
		capacity = recCapacity
	}
	if r.Units < 0 || r.Units > capacity {
		return "", 0, 0, api.BadRequest(i18n.T("units %d is out of range for %s (0 to %d)", "units %d 超出 %s 容量（0～%d）"), r.Units, name, capacity)
	}
	wait, err := waitOf(r.WaitSec, lockWaitDefault)
	if err != nil {
		return "", 0, 0, err
	}
	return name, capacity, wait, nil
}

// recSessionError: while the session is locked or the screen is off, the monitors have no working vertical sync and recording timing is invalid, so the rec lock is refused (409 session_locked).
// Other locks are not affected. An unknown session state (sess is nil because the system event listener did not start) is not refused.
func recSessionError(name string, sess *api.Session) error {
	if name != "rec" || sess == nil || !sess.Locked && !sess.ScreenOff {
		return nil
	}
	var parts []string
	if sess.Locked {
		parts = append(parts, i18n.T("session locked", "会话已锁屏"))
	}
	if sess.ScreenOff {
		parts = append(parts, i18n.T("screen off", "显示器已关闭"))
	}
	return api.Fail(http.StatusConflict, api.CodeSessionLocked, i18n.T("Windows state: %s. Without working vertical sync the recording timing is invalid, so the recording lock is refused; unlock the session, turn the screen on and retry (if it is still refused then, run wingrid serve-stop and retry: serve queries the session state again when it restarts)", "Windows %s，显示器垂直同步失效、录帧时序无效，不受理录帧锁；解锁并亮屏后重试（确已解锁亮屏仍被拒时，wingrid serve-stop 后重试，serve 重启会重新查询会话状态）"), strings.Join(parts, i18n.T(", ", "、")))
}

// stopTimeout turns timeoutSec of /stop into the time to wait for a normal close: 0 to 60, where 0 means 10 seconds; out of range is a 400.
func stopTimeout(sec int, def time.Duration) (time.Duration, error) {
	if sec < 0 || sec > stopTimeoutMaxSec {
		return 0, api.BadRequest(i18n.T("timeoutSec %d is out of range (0 to %d)", "timeoutSec %d 超出范围（0～%d）"), sec, stopTimeoutMaxSec)
	}
	if sec == 0 {
		return def, nil
	}
	return time.Duration(sec) * time.Second, nil
}
