//go:build cgo

package winmgr

import (
	"os"
	"testing"
	"time"

	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/mac"
	"github.com/bugstan/wingrid/internal/state"
)

func TestWindowChange(t *testing.T) {
	win := func(x, w int, iconic, full bool) Window {
		return Window{Zoomed: full, WinInfo: WinInfo{Iconic: iconic, Frame: geom.Rect{X: x, W: w, H: 100}}}
	}
	base := win(0, 50, false, false)
	placed := geom.Rect{X: 9, W: 50, H: 100}
	for _, c := range []struct {
		last *Window
		cur  Window
		want string
	}{
		{nil, base, ""}, {&base, base, ""}, {&base, win(5, 50, false, false), "move"}, {&base, win(5, 60, false, false), "resize"},
		{&base, win(0, 50, true, false), "minimize"}, {&base, win(0, 90, false, true), "maximize"}, {&base, win(9, 50, false, false), ""},
	} {
		if got := windowChange(c.last, c.cur, &placed); got != c.want {
			t.Errorf("%+v -> %+v: %q, want %q", c.last, c.cur, got, c.want)
		}
	}
	icon := win(0, 50, true, false)
	if got := windowChange(&icon, base, nil); got != "unminimize" {
		t.Errorf("restored: %q", got)
	}
}

func TestProcessCreated(t *testing.T) {
	c, err := ProcessCreated(uint32(os.Getpid()))
	if ms := state.FiletimeToUnixMS(c); err != nil || time.Since(time.UnixMilli(ms)).Abs() > time.Hour {
		t.Errorf("start time %v, %v", time.UnixMilli(ms), err)
	}
}

// The Dock changes its size with the number of icons; only larger changes count.
func TestSteadyWork(t *testing.T) {
	bounds, work := geom.Rect{W: 1700, H: 970}, geom.Rect{Y: 30, W: 1700, H: 858}
	for _, c := range []struct{ work, want geom.Rect }{
		{work, work}, {geom.Rect{Y: 30, W: 1700, H: 860}, work}, {geom.Rect{Y: 30, W: 1700, H: 840}, work},
		{geom.Rect{Y: 30, W: 1700, H: 940}, geom.Rect{Y: 30, W: 1700, H: 940}},
	} {
		if got := steadyWork("test", bounds, c.work); got != c.want {
			t.Errorf("%v: %v, want %v", c.work, got, c.want)
		}
	}
	if got := steadyWork("test", geom.Rect{W: 1700, H: 960}, work); got != work {
		t.Errorf("other bounds: %v", got)
	}
}

func TestHitAt(t *testing.T) {
	all := mac.Rect{W: 1700, H: 970}
	shown := []mac.Display{{Bounds: all, Work: mac.Rect{Y: 30, W: 1700, H: 858}}}
	hides := []mac.Display{{Bounds: all, Work: mac.Rect{Y: 30, W: 1700, H: 940}}}
	dock := mac.Window{PID: 5, Layer: dockLayer, Alpha: 1, Bounds: all}
	app := mac.Window{PID: 7, Alpha: 1, Bounds: mac.Rect{Y: 30, W: 1000, H: 940}}
	for _, c := range []struct {
		name string
		x, y int
		ds   []mac.Display
		ws   []mac.Window
		pid  uint32
		dock bool
	}{
		{"window, Dock elsewhere", 100, 500, shown, []mac.Window{dock, app}, 7, false},
		{"Dock", 100, 920, shown, []mac.Window{dock, app}, 0, true},
		{"menu bar", 100, 10, shown, []mac.Window{dock, app}, 0, false},
		{"desktop", 1200, 500, shown, []mac.Window{dock, app}, 0, false},
		{"hiding Dock is shown", 100, 920, hides, []mac.Window{dock, app}, 0, true},
		{"hiding Dock is shown at the right", 1690, 500, hides, []mac.Window{dock, app}, 0, true},
		{"hiding Dock is shown, click elsewhere", 500, 500, hides, []mac.Window{dock, app}, 7, false},
		{"hiding Dock is hidden", 100, 920, hides, []mac.Window{app}, 7, false},
	} {
		if got := hitAt(c.x, c.y, c.ds, c.ws); got.pid != c.pid || got.dock != c.dock {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
}

// Who caused an instance to become active: the last click and Command+Tab decide.
func TestForegroundSource(t *testing.T) {
	const pid, h = uint32(7), uintptr(7)<<32 | 1
	now := time.Now()
	idle := mac.Input{DownAgoMS: 1 << 40, UpAgoMS: 1 << 40}
	press := func(ago int64) mac.Input { return mac.Input{DownAgoMS: ago, UpAgoMS: 1 << 40} }
	on := func(c click) func(int, int) click { return func(int, int) click { return c } }
	user := func(s *fgState, at time.Time) bool {
		src := s.source(pid, h, at)
		return ClickedOn(src, h) || TaskbarClick(src) || ShellSwitch(src)
	}
	for _, c := range []struct {
		name string
		in   mac.Input
		hit  click
		want bool
	}{
		{"no input", idle, click{}, false},
		{"click on the instance", press(20), click{pid: pid}, true},
		{"click on another window", press(20), click{pid: 8}, false},
		{"click on the Dock", press(20), click{dock: true}, true},
		{"old click on the instance", press(5000), click{pid: pid}, false},
	} {
		var s fgState
		s.sample(c.in, now, on(c.hit))
		if got := user(&s, now); got != c.want {
			t.Errorf("%s: user %v, want %v", c.name, got, c.want)
		}
	}

	// The window that was hit counts, not the one that is there when the same click is measured again
	var s fgState
	s.sample(press(5), now, on(click{pid: 8}))
	s.sample(press(31), now.Add(25*time.Millisecond), on(click{pid: pid}))
	if user(&s, now.Add(30*time.Millisecond)) {
		t.Error("a click on another window was attributed to the instance that covered it afterwards")
	}

	// Command+Tab, held for a while and released
	s = fgState{}
	for i, in := range []mac.Input{{Cmd: true}, {Cmd: true, Tab: true}, {Cmd: true}, {Cmd: true}, {}} {
		in.DownAgoMS, in.UpAgoMS = 1<<40, 1<<40
		s.sample(in, now.Add(time.Duration(i)*time.Second), on(click{}))
	}
	if !user(&s, now.Add(3*time.Second+100*time.Millisecond)) {
		t.Error("Command+Tab was not recognized")
	}
	if user(&s, now.Add(10*time.Second)) {
		t.Error("Command+Tab must not count forever")
	}
	// Command without Tab (such as Command+C)
	s = fgState{}
	s.sample(mac.Input{Cmd: true, DownAgoMS: 1 << 40, UpAgoMS: 1 << 40}, now, on(click{}))
	if user(&s, now) {
		t.Error("Command alone is no switch")
	}
}

// The foreground goes back to an instance that the user had brought there, such as after a dialog of wingrid: not an incident.
func TestReturnToUsersInstance(t *testing.T) {
	const pid = 4_000_000 // no such process
	var got []FgSource
	tr := &Tracker{items: map[int]*tracked{9533: {}}, cb: Callbacks{
		OnForeground: func(_ int, _ uintptr, src FgSource) { got = append(got, src) },
		Logf:         t.Logf,
	}}
	tr.items[9533].PID, tr.items[9533].port = pid, 9533
	tr.fg.down = click{at: time.Now(), pid: pid}
	tr.onActivated(pid)
	if len(got) != 1 || tr.fg.user != pid {
		t.Fatalf("click on the instance: %d events, user %d", len(got), tr.fg.user)
	}
	tr.fg.down = click{at: time.Now().Add(-time.Minute), pid: pid}
	tr.onActivated(uint32(os.Getpid()))
	tr.onActivated(pid)
	if h := appHandle(pid); len(got) != 2 || JudgeForeground(h, h, got[1]) != ForegroundReturned {
		t.Errorf("%v", got[1:])
	}
}
