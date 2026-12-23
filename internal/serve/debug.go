package serve

import (
	"time"

	"github.com/bugstan/wingrid/internal/api"
	"github.com/bugstan/wingrid/internal/i18n"
	"github.com/bugstan/wingrid/internal/syswatch"
	"github.com/bugstan/wingrid/internal/ui"
)

// debugRoutes registers routes for testing a development instance; the default instance does not have them. They simulate system events and
// show or hide the tray popup panel, menu and confirmation dialog without moving the user's mouse.
func (s *server) debugRoutes() {
	h := s.api.Handle
	h("/debug/sysevent", func(b []byte) (any, error) {
		var r struct{ Kind, Detail string }
		if err := api.Decode(b, &r); err != nil {
			return nil, err
		}
		s.onSystemEvent(syswatch.Event{Kind: r.Kind, At: time.Now(), Detail: "simulated: " + r.Detail})
		return map[string]any{"injected": r.Kind}, nil
	})
	h("/debug/tray", func(b []byte) (any, error) {
		var r struct{ Action string }
		if err := api.Decode(b, &r); err != nil {
			return nil, err
		}
		t, ok := s.ui.(*ui.Tray)
		if !ok {
			return nil, api.Conflict("%s", i18n.T("the tray is not running", "托盘没有运行"))
		}
		switch r.Action {
		case "popup":
			t.DebugPopup(true)
		case "popup-hide":
			t.DebugPopup(false)
		case "menu":
			t.DebugMenu()
		case "menu-end":
			t.DebugEndMenu()
		case "dialog": // show a confirmation dialog without waiting for it, to check quitting while a dialog is open
			go t.Confirm(i18n.T("wingrid test", "wingrid 测试"), i18n.T("Test dialog. Click any button to close it.", "测试用对话框，点任意按钮关闭。"), []string{i18n.T("Details", "详细信息")}, i18n.T("OK", "确定"))
		default:
			return nil, api.BadRequest("%s", i18n.T("action: popup / popup-hide / menu / menu-end / dialog", "action：popup / popup-hide / menu / menu-end / dialog"))
		}
		return map[string]any{"action": r.Action}, nil
	})
}
