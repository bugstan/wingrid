package serve

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/bugstan/wingrid/internal/api"
)

// The rec lock is refused while the session is locked or the screen is off (409 session_locked); other locks are not affected; an unknown session state (the listener did not start) is not refused.
func TestRecSessionError(t *testing.T) {
	for _, c := range []struct {
		name string
		sess *api.Session
		want string // text expected in the error; empty: not refused
	}{
		{"rec", &api.Session{Locked: true}, "session locked"},
		{"rec", &api.Session{ScreenOff: true}, "screen off"},
		{"rec", &api.Session{Locked: true, ScreenOff: true}, "session locked, screen off"},
		{"rec", &api.Session{}, ""},
		{"rec", nil, ""},
		{"site-65", &api.Session{Locked: true, ScreenOff: true}, ""},
	} {
		err := recSessionError(c.name, c.sess)
		if c.want == "" {
			if err != nil {
				t.Errorf("%s %+v should not be refused: %v", c.name, c.sess, err)
			}
			continue
		}
		var se *api.StatusError
		if !errors.As(err, &se) || se.Code != http.StatusConflict || se.Kind != api.CodeSessionLocked {
			t.Errorf("%s %+v should give 409 session_locked: %v", c.name, c.sess, err)
			continue
		}
		if !strings.Contains(se.Msg, c.want) || !strings.Contains(se.Msg, "recording timing is invalid") {
			t.Errorf("%s %+v wrong message: %s", c.name, c.sess, se.Msg)
		}
	}
}
