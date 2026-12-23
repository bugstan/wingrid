package serve

// Tray integration: the data of internal/ui is converted from the same view as /status (UISnapshot), and menu actions call the operations of serve.

import (
	"fmt"
	"path/filepath"
	"time"

	"github.com/bugstan/wingrid/assets"
	"github.com/bugstan/wingrid/internal/api"
	"github.com/bugstan/wingrid/internal/config"
	"github.com/bugstan/wingrid/internal/i18n"
	"github.com/bugstan/wingrid/internal/osutil"
	"github.com/bugstan/wingrid/internal/state"
	"github.com/bugstan/wingrid/internal/ui"
)

// uiSnapshot provides the data for the tray's popup panel and menu. It runs on the UI thread (every second while the panel is shown) and must return
// quickly, so it returns a cache; when the cache is older than 1 second it is refreshed in the background (one refresh at a time).
func (s *server) uiSnapshot() ui.Snapshot {
	s.uiMu.Lock()
	defer s.uiMu.Unlock()
	if time.Since(s.uiAt) > time.Second && !s.uiBusy {
		s.uiBusy = true
		go func() {
			snap := s.buildUISnapshot()
			s.uiMu.Lock()
			s.uiCache, s.uiAt, s.uiBusy = snap, time.Now(), false
			s.uiMu.Unlock()
		}()
	}
	return s.uiCache
}

func (s *server) buildUISnapshot() ui.Snapshot {
	st, err := s.status()
	if err != nil {
		return ui.Snapshot{}
	}
	return UISnapshot(*st, time.Now())
}

// startUI starts the tray; on failure it returns an error (and serve fails to start).
func (s *server) startUI() (*ui.Tray, error) {
	var tray *ui.Tray
	confirm := func(title, text string, details []string, ok string) bool {
		return tray != nil && tray.Confirm(title, text, details, ok)
	}
	act := ui.Actions{
		Keep: func(port int, keep bool) {
			if err := s.setKeep(port, keep); err != nil {
				s.logf("cannot change the keep setting of an instance: %v", err)
				s.notifyOnly(i18n.T("Could not change the keep setting", "设置实例保留失败"), err.Error())
			}
		},
		Cleanup: func(mode string, minutes int) {
			if err := s.setCleanup(state.CleanupConfig{Mode: mode, Minutes: minutes}); err != nil {
				s.logf("cannot save the auto-cleanup settings: %v", err)
			}
		},
		Hold:    func(port int) { _, _ = s.setHold(port, true) },
		Release: func(port int) { _, _ = s.setHold(port, false) },
		Peek:    s.peek,
		Close: func(port int) {
			if confirm(i18n.T("Close instance", "关闭实例"), fmt.Sprintf(i18n.T("Close the Chrome instance on port %d normally?", "正常关闭端口 %d 的 Chrome 实例？"), port), nil, i18n.T("Close instance", "关闭实例")) {
				_, _ = s.closeInstance(port, 10*time.Second, "tray menu")
			}
		},
		PlaceAll:  func() { _, _ = s.placeAll(false) },
		PauseAll:  func() { s.holdAll(true) },
		ResumeAll: func() { s.holdAll(false) },
		Reap: func() {
			picks, err := s.reapPlan(api.ReapReq{})
			if err != nil {
				return
			}
			if len(picks) == 0 {
				s.notifyOnly(i18n.T("No instances to clean up", "没有需要清理的实例"), i18n.T("No instance is idle, was started more than 2 hours ago, or is an orphan with a broken pipe.", "空闲、启动超过 2 小时或管道已断（无主）的实例都没有。"))
				return
			}
			if confirm(i18n.T("Clean up leftover instances", "清理遗留实例"), i18n.T("These instances will be closed normally: those that are idle or were started more than 2 hours ago, and orphans whose pipe is broken so that nothing can control them (regardless of age).", "将正常关闭以下实例（空闲或启动超过 2 小时的，以及管道已断、已无人能控制的无主实例——后者不看时长）。"), ReapDetails(picks), fmt.Sprintf(i18n.T("Close instances (%d)", "关闭这 %d 个实例"), len(picks))) {
				for _, p := range picks {
					_, _ = s.closeExpectedInstance(p.Port, 10*time.Second, "tray cleanup: "+p.Reason, &p)
				}
			}
		},
		OpenLog: func() { osutil.Open(filepath.Join(config.Dir(), "serve.log")) },
		OpenDir: func() { osutil.Open(config.Dir()) },
		Quit: func() {
			insts := s.store.Copy().Sorted()
			text := i18n.T("Quit wingrid? The tray, auto-restore, window event recording and the CDP proxy will all stop.", "退出 wingrid：托盘、自动归位、窗口事件记录与 CDP 代理都会停止。")
			ok := i18n.T("Quit", "退出")
			if len(insts) > 0 {
				text += i18n.T(" All instances will close with it.", "所有实例会随之关闭。")
				ok = fmt.Sprintf(i18n.T("Quit and close instances (%d)", "退出并关闭 %d 个实例"), len(insts))
			}
			if confirm(i18n.T("Quit wingrid", "退出 wingrid"), text, QuitDetails(insts), ok) {
				s.requestQuit()
			}
		},
		Yield:   func(m string) { s.trayYield(m, true) },
		Reclaim: func(m string) { s.trayYield(m, false) },
	}
	t, err := ui.RunWith(assets.TrayICO, s.uiSnapshot, act, ui.Options{Tip: trayTip(), Logf: s.logf})
	if err != nil {
		return nil, fmt.Errorf(i18n.T("tray failed to start: %w", "托盘启动失败：%w"), err)
	}
	tray = t
	go func() { // prepare the data in advance so that the first hover already shows content
		snap := s.buildUISnapshot()
		s.uiMu.Lock()
		s.uiCache, s.uiAt = snap, time.Now()
		s.uiMu.Unlock()
	}()
	return t, nil
}

// trayYield runs yield / reclaim (including opening the primary monitor) from the tray's monitor menu. A failure is logged and shown as a notification, not
// swallowed: for example, when the identity of the primary monitor cannot be read for the moment, the user would otherwise believe it is open while waiting requests still fail because it is not.
func (s *server) trayYield(monitor string, yield bool) {
	if _, err := s.setYield(monitor, yield); err != nil {
		title, text := YieldFailNotice(monitor, yield, err)
		s.logf("tray: %s", text)
		s.notifyOnly(title, text)
	}
}

// notifyOnly shows a notification without adding it to the recent notices (for the results of menu actions).
func (s *server) notifyOnly(title, text string) {
	if s.ui != nil {
		s.ui.Notify(title, text)
	}
}

// trayTip is the name of the tray icon (ui also uses it as the title of the popup panel).
func trayTip() string {
	if config.Dev.Enabled {
		return i18n.T("wingrid development instance", "wingrid 开发实例")
	}
	return "wingrid"
}
