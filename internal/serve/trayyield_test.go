package serve

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"

	"github.com/bugstan/wingrid/internal/api"
)

func TestYieldFailNotice(t *testing.T) {
	err := api.Conflict("the identity of the primary monitor (Center · AOC M27Q100 (27\", primary, DISPLAY5)) cannot be read for the moment (common while the session is locked or the display mode is switching); open the primary monitor later")
	title, text := YieldFailNotice("DISPLAY5", false, err)
	if title != "Could not reclaim / open the monitor" || !strings.Contains(text, "DISPLAY5") || !strings.Contains(text, "cannot be read for the moment") {
		t.Fatalf("notification for a failure to open the primary monitor: %q %q", title, text)
	}
	title, text = YieldFailNotice("DISPLAY1", true, errors.New("no such monitor"))
	if title != "Could not yield the monitor" || !strings.Contains(text, "Could not yield DISPLAY1: no such monitor") {
		t.Fatalf("notification for a failure to yield: %q %q", title, text)
	}
}

// The tray must not drop the error of setYield (`_, _ = s.setYield(...)`): on failure trayYield has to log it and notify.
func TestTrayYieldErrorsNotDropped(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "tray.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	ast.Inspect(f, func(n ast.Node) bool {
		as, ok := n.(*ast.AssignStmt)
		if !ok || len(as.Rhs) != 1 || len(as.Lhs) != 2 {
			return true
		}
		call, ok := as.Rhs[0].(*ast.CallExpr)
		if !ok || calleeName(call.Fun) != "setYield" {
			return true
		}
		calls++
		if id, ok := as.Lhs[1].(*ast.Ident); ok && id.Name == "_" {
			t.Errorf("%s: the error of setYield is dropped, so clicking in the tray would do nothing visible", fset.Position(as.Pos()))
		}
		return true
	})
	if calls == 0 {
		t.Fatal("no call of setYield found in tray.go; check whether it was renamed")
	}
}
