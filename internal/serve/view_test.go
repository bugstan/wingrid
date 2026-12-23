package serve

import (
	"strings"
	"testing"
	"time"

	"github.com/bugstan/wingrid/internal/alloc"
	"github.com/bugstan/wingrid/internal/api"
	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/state"
	"github.com/bugstan/wingrid/internal/winmgr"
)

func TestStatusText(t *testing.T) {
	st := StatusView{
		Slots: []winmgr.SlotStatus{
			{Slot: geom.Slot{No: 1, Device: "DISPLAY1"}, Free: false, Occupants: []winmgr.Occupant{{Port: 9534}, {Process: "Telegram.exe", Title: "OPS"}}},
			{Slot: geom.Slot{No: 2, Device: "DISPLAY1"}, Free: true},
			{Slot: geom.Slot{No: 4, Device: "DISPLAY9"}, Yielded: true},
			{Slot: geom.Slot{No: 9, Device: "DISPLAY5", Rect: geom.Rect{W: 637, H: 1392}, Logical: geom.Size{W: 424, H: 928}, Viewport: geom.ViewportOf(637, 1392)}, Yielded: true},
		},
		Monitors: []alloc.Monitor{
			{Monitor: geom.Monitor{Device: "DISPLAY5", Primary: true, Position: "Center", Vendor: "AOC", Name: "M27Q100", SizeInch: 27, Bounds: geom.Rect{W: 2560, H: 1440}, Scale: 1, RefreshHz: 120}, Yielded: true, AllSlots: 4},
			{Monitor: geom.Monitor{Device: "DISPLAY9", Position: "Left"}, Yielded: true, AllSlots: 4},
		},
		Instances: []InstView{
			{Port: 9534, PID: 7, Mode: "pipe", StartedAt: time.Now().UnixMilli(), Reg: &state.Inst{Owner: "agentA", Slot: 1, CDP: map[string]int{"block:Page.bringToFront": 2}}, Windows: []WinView{{Slot: 1}}, Flags: []string{"hold"}},
			{Port: 9533, PID: 8, Mode: "pipe", IdleMS: 700_000, Flags: []string{"unregistered", "idle"}},
		},
		Locks:   map[string]*state.LockState{"rec": {Holders: []state.Holder{{Port: 9534, Owner: "agentA"}}}, "site-80": {Holders: []state.Holder{{Port: 9533, Owner: "agentB"}}}, "site-65": {}},
		Yielded: []string{"DISPLAY9", "DISPLAY5"},
		Serve:   &ServeView{PID: 99, StartedAt: time.Now().UnixMilli() - 90_000},
	}
	got := StatusText(st)
	for _, want := range []string{
		"occupied: Chrome instance 9534, Telegram.exe \"OPS\"", "free", "yielded",
		"Port 9534  PID 7  pipe + proxy", "owner agentA", "window in slot 1", "proxy records block:Page.bringToFront×2", "[auto-restore paused]",
		"Port 9533  PID 8  pipe + proxy", "[unregistered", "[idle 11 min]", "Lock rec   9534 agentA", "Lock site-80 9533 agentB", "Monitors without slot allocation (yielded / primary monitor not open): Left (DISPLAY9); Center · AOC M27Q100 (27\", primary, DISPLAY5)",
		"Monitor Center · AOC M27Q100 (27\", primary, DISPLAY5): 2560×1440, scale 100%, 120 Hz, primary monitor not open (4 slots)",
		"Slot 9  Center DISPLAY5  position 0,0  size 637x1392 (logical 424x928, viewport about 420x896)  primary monitor not open", "Slot 4  Left DISPLAY9  position",
		"Slot 1  DISPLAY1  position", "serve is running (PID 99, up 1 min)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Lock site-65") {
		t.Errorf("a lock without holders and waiters must not be listed:\n%s", got)
	}
	if !strings.Contains(StatusText(StatusView{}), "serve is not running") {
		t.Error("without serve the text should say that it was queried locally")
	}
}

func TestDetailsAndEnv(t *testing.T) {
	if d := ReapDetails([]state.ReapPick{{Port: 9533, Reason: "idle 12 min"}}); len(d) != 1 || d[0] != "Port 9533: idle 12 min" {
		t.Error(d)
	}
	if d := QuitDetails([]*state.Inst{{Port: 9534, Slot: 2, Owner: "a"}}); d[0] != "Slot 2 a 9534" {
		t.Error(d)
	}
	if got := LeaseEnvText(9536, "tok"); got != "export WINGRID_CDP_URL='http://127.0.0.1:9536/tok'\nexport WINGRID_PORT=9536\nexport WINGRID_TOKEN='tok'\n" {
		t.Error(got)
	}
}

// /events: a session that is locked or whose screen is off at the time of the query also counts as moved (including when it was already locked before the recording started and the instance has no lock event),
// and session has the current state; without a session state (the system event listener did not start) only the events count.
func TestEventsViewSession(t *testing.T) {
	for _, c := range []struct {
		name  string
		evs   []state.Event
		sess  *api.Session
		moved bool
	}{
		{"normal", nil, &api.Session{}, false},
		{"locked before the recording", nil, &api.Session{Locked: true}, true},
		{"screen off before the recording", nil, &api.Session{ScreenOff: true}, true},
		{"focus records do not count", []state.Event{{Kind: "focus:transient"}}, &api.Session{}, false},
		{"locked during it and unlocked again", []state.Event{{Kind: "lock"}}, &api.Session{}, true},
		{"no session state", nil, nil, false},
	} {
		v := NewEventsView(9534, 100, c.evs, 50, nil, c.sess)
		if v.Moved != c.moved {
			t.Errorf("%s: moved=%v, want %v", c.name, v.Moved, c.moved)
		}
		if v.Session != c.sess {
			t.Errorf("%s: session should be returned unchanged", c.name)
		}
	}
}

// The text form of /status says while the session is locked / the screen is off that recordings are invalid.
func TestStatusTextSession(t *testing.T) {
	got := StatusText(StatusView{Session: &api.Session{Locked: true, ScreenOff: true}})
	if !strings.Contains(got, "Session: locked, screen off (recording timing is invalid now)") {
		t.Errorf("session state missing:\n%s", got)
	}
	if strings.Contains(StatusText(StatusView{Session: &api.Session{}}), "Session: ") {
		t.Error("no session state should be written when all is normal")
	}
}
