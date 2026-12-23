package serve

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bugstan/wingrid/internal/alloc"
	"github.com/bugstan/wingrid/internal/api"
	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/ui"
)

// funcCalls parses the body of function fn in file and returns the called function names with the position of their first occurrence.
func funcCalls(t *testing.T, file, fn string) map[string]token.Pos {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	calls := map[string]token.Pos{}
	found := false
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Name.Name != fn || fd.Body == nil {
			continue
		}
		found = true
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			if x, ok := n.(*ast.CallExpr); ok {
				if _, seen := calls[calleeName(x.Fun)]; !seen {
					calls[calleeName(x.Fun)] = x.Pos()
				}
			}
			return true
		})
	}
	if !found {
		t.Fatalf("%s has no function %s", file, fn)
	}
	return calls
}

// The periodic check must close an orphan by the PID and creation time from the snapshot of the decision (ReapPick), not by port with a new snapshot:
// that snapshot is slightly older than the live records, so an instance that just exited normally is taken for an orphan, and closing by port would close the new instance that has just been given the port.
func TestReconcileClosesOrphanByIdentity(t *testing.T) {
	calls := funcCalls(t, "serve.go", "reconcile")
	if _, ok := calls["closeInstance"]; ok {
		t.Error("reconcile should not close an orphan by port with closeInstance")
	}
	if _, ok := calls["closeExpectedInstance"]; !ok {
		t.Error("reconcile should call closeExpectedInstance with a ReapPick")
	}
	if _, ok := calls["ProcessCreated"]; !ok {
		t.Error("reconcile should get the creation time of the orphan process for the ReapPick")
	}
}

// The control API listens only after window tracking (with its hooks) and the tray have started, because /health then reports ready; a failed start is written to serve.log.
func TestServeReadyAfterHooksAndTray(t *testing.T) {
	calls := funcCalls(t, "serve.go", "Run")
	listen, ok1 := calls["Listen"]
	tracker, ok2 := calls["StartTracker"]
	tray, ok3 := calls["startUI"]
	if !ok1 || !ok2 || !ok3 {
		t.Fatalf("Run should call Listen, StartTracker and startUI: %v", calls)
	}
	if listen < tracker || listen < tray {
		t.Error("the control API must listen only after window tracking and the tray have started (otherwise /health reports ready although the hooks or the tray failed)")
	}
	if src, _ := os.ReadFile("serve.go"); !strings.Contains(string(src), "s.logf(\"%s%v\", serveStartFailMark, err)") {
		t.Error("Run should write the reason of a failed start with serveStartFailMark (Start looks for it)")
	}
}

// Start reports the reason at once when it finds that serve wrote a failed start before it was ready; the timeout error includes the last lines of serve.log and serve-crash.log.
func TestServeStartReportsReason(t *testing.T) {
	since := time.Date(2026, 10, 2, 15, 0, 0, 0, time.Local)
	log := "2026-10-02 14:59:59.000 serve failed to start: old failure\n" +
		"2026-10-02 15:00:01.250 serve starting (PID 7, build x)\n" +
		"2026-10-02 15:00:01.500 serve failed to start: window tracking failed to start: low-level mouse hook not installed\n"
	why, ok := serveStartFailure(log, since)
	if !ok || why != "window tracking failed to start: low-level mouse hook not installed" {
		t.Errorf("reason of the failed start: %q %v", why, ok)
	}
	if _, ok := serveStartFailure("2026-10-02 14:59:59.000 serve failed to start: old failure\n", since); ok {
		t.Error("a failure logged before the launch does not count")
	}
	err := serveNotReadyError(`C:\x\serve.log`, "2026-10-02 15:00:01.250 serve starting (PID 7)\n", "---- serve started\npanic: broken\n")
	if err == nil || !strings.Contains(err.Error(), "serve starting (PID 7)") || !strings.Contains(err.Error(), "panic: broken") {
		t.Errorf("the timeout error should include the last log lines: %v", err)
	}
}

// While the monitor identity cannot be read, a reclaim must not delete a record by device name either (it could be that of another monitor): always report a conflict to retry later.
func TestYieldUnreadIdentityRefused(t *testing.T) {
	unread := geom.Monitor{Device: "DISPLAY2", Label: "Right"}
	for _, yield := range []bool{true, false} {
		if yieldIdentityError(unread, true, yield) == nil {
			t.Errorf("an unreadable identity should report a conflict with yield=%v", yield)
		}
	}
	if yieldIdentityError(geom.Monitor{Device: "DISPLAY2", ID: "X"}, true, false) != nil {
		t.Error("a readable identity should be allowed")
	}
}

// place / placeAll do not adopt starting ports (there would be two live records, and on a normal stop the other one would falsely report "exited unexpectedly").
func TestPlaceAllSkipsStartingPorts(t *testing.T) {
	if calls := funcCalls(t, "place.go", "placeAll"); calls["isStarting"] == token.NoPos {
		t.Error("placeAll should skip starting ports (isStarting)")
	}
	if calls := funcCalls(t, "place.go", "place"); calls["isStarting"] == token.NoPos {
		t.Error("place should refuse starting ports (isStarting)")
	}
}

// Commands of the tray menu "Monitors" find the monitor by identity: if the monitors are renumbered after the menu was built (docking, replugging), a click still means the original one.
func TestTrayMonitorMenuFollowsIdentity(t *testing.T) {
	a := geom.Monitor{Device: "DISPLAY2", ID: `AOC2702\5&1&0&UID2`, TargetRead: true, Bounds: geom.Rect{X: 0, W: 2560, H: 1440}, Vendor: "AOC", Name: "M27Q100"}
	b := geom.Monitor{Device: "DISPLAY3", ID: `DEL4100\5&2&0&UID3`, TargetRead: true, Bounds: geom.Rect{X: 2560, W: 2560, H: 1440}, Vendor: "DEL", Name: "U2720Q"}
	before := []geom.Monitor{a, b}
	geom.Annotate(before)
	snap := UISnapshot(StatusView{Monitors: alloc.MonitorsOf(before, nil, nil, nil)}, time.Now())
	items, _ := ui.BuildMenu(snap)
	var cmd *ui.Cmd
	var walk func([]ui.MenuItem)
	walk = func(ms []ui.MenuItem) {
		for i := range ms {
			if ms[i].Cmd.Kind == ui.CmdYield && strings.Contains(ms[i].Label, "M27Q100") {
				cmd = &ms[i].Cmd
			}
			walk(ms[i].Sub)
		}
	}
	walk(items)
	if cmd == nil {
		t.Fatal("the menu has no command to yield the AOC monitor")
	}
	a.Device, b.Device = "DISPLAY3", "DISPLAY2" // renumbered after the menu was built
	after := []geom.Monitor{a, b}
	geom.Annotate(after)
	m, err := geom.ResolveMonitor(after, cmd.Monitor)
	if err != nil || m.ID != a.ID {
		t.Errorf("menu command %q now points to %s (%v), want the original AOC monitor", cmd.Monitor, m.Device, err)
	}
}

// place must check for starting ports only after taking the snapshot under layoutMu: a new start may take the port while waiting for the lock, and checking first would adopt it a second time.
func TestPlaceChecksStartingAfterSnapshot(t *testing.T) {
	calls := funcCalls(t, "place.go", "place")
	starting, ok1 := calls["isStarting"]
	snap, ok2 := calls["snapshot"]
	lock, ok3 := calls["Lock"]
	if !ok1 || !ok2 || !ok3 || starting < snap || starting < lock {
		t.Errorf("place should check for starting ports after taking layoutMu and the snapshot: %v", calls)
	}
}

// When the tray sends an identity key while the monitor identity cannot be read, report 409 "cannot read ... right now", as yieldIdentityError does, not 400 "gone".
func TestResolveYieldKeyUnreadIdentity(t *testing.T) {
	unread := []geom.Monitor{{Device: "DISPLAY2", Label: "Right"}, {Device: "DISPLAY3"}}
	_, err := resolveYieldMonitor(unread, `DISPLAY2@AOC2702\5&1&0&UID2`)
	var se *api.StatusError
	if !errors.As(err, &se) || se.Code != 409 || !strings.Contains(se.Msg, "cannot read the monitor identity right now") {
		t.Errorf("an unreadable identity should report 409 cannot read: %v", err)
	}
	known := []geom.Monitor{{Device: "DISPLAY2", ID: "X"}}
	if _, err := resolveYieldMonitor(known, `DISPLAY2@AOC2702\5&1&0&UID2`); !errors.As(err, &se) || se.Code != 400 {
		t.Errorf("a readable identity without this monitor should still report 400: %v", err)
	}
}

// Each serve.log line has the PID of the process that wrote it, so the lines of the loser can be told from those of the winner when two serve processes are launched at once; the reason of a failed start is still found.
func TestServeLogLineHasPID(t *testing.T) {
	at := time.Date(2026, 10, 2, 15, 0, 1, 500e6, time.Local)
	line := logLine(at, 4321, "serve failed to start: tray failed to start")
	if !strings.HasPrefix(line, "2026-10-02 15:00:01.500 ") || !strings.Contains(line, "4321") {
		t.Errorf("a log line should have the time and the PID: %q", line)
	}
	if why, ok := serveStartFailure(line, at.Add(-time.Second)); !ok || why != "tray failed to start" {
		t.Errorf("the reason should be found in a line with a PID: %q %v", why, ok)
	}
}

// calleeName is the name of a called function or method.
func calleeName(e ast.Expr) string {
	switch f := e.(type) {
	case *ast.Ident:
		return f.Name
	case *ast.SelectorExpr:
		return f.Sel.Name
	}
	return ""
}
