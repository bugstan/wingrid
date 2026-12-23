package main

// Static check: a pointer passed to Win32 must be written as uintptr(unsafe.Pointer(...)) directly in the call argument.
// Only then does the compiler, following //go:uintptrescapes (LazyProc.Call, measure.comCall, ui.callEsc), move the target to the heap and keep it alive.
// When it is converted in a helper function (such as the former ui.ptr(&x)), x stays on the stack. If a callback into Go or a growing / shrinking stack moves the
// stack during the call, Windows writes to the old address and corrupts the freed stack (serve crashed with 0xc0000005, and the tray lost WM_CLOSE and could not exit).
// syscall.SyscallN only keeps the target alive without making it escape, so a pointer in its arguments is a violation too (use a wrapper with //go:uintptrescapes).

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// Call targets that receive pointers as uintptr arguments and declare //go:uintptrescapes
var escapingCallees = map[string]bool{"Call": true, "comCall": true, "callEsc": true}

func TestSyscallPointerArgs(t *testing.T) {
	fset := token.NewFileSet()
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if err != nil {
			return err
		}
		// Wrapper functions in this module must declare //go:uintptrescapes, or the pointer targets in the arguments stay on the stack
		for _, d := range f.Decls {
			if fd, ok := d.(*ast.FuncDecl); ok && fd.Recv == nil && escapingCallees[fd.Name.Name] &&
				(fd.Doc == nil || !strings.Contains(fd.Doc.Text()+directives(fd.Doc), "go:uintptrescapes")) {
				t.Errorf("%s: %s lacks //go:uintptrescapes", fset.Position(fd.Pos()), fd.Name.Name)
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			name := calleeName(call.Fun)
			switch {
			case name == "SyscallN":
				for _, a := range call.Args[1:] {
					if mentionsPointer(a) {
						t.Errorf("%s: an argument of syscall.SyscallN contains a pointer (kept alive but not escaping, invalid once the stack moves); use a wrapper with //go:uintptrescapes", fset.Position(a.Pos()))
					}
				}
			case escapingCallees[name]:
				for _, a := range call.Args {
					if c, ok := a.(*ast.CallExpr); ok && !isUintptrConv(c) && mentionsPointer(c) {
						t.Errorf("%s: a pointer is converted to uintptr in a helper function before it is passed to %s, so its target stays on the stack; write uintptr(unsafe.Pointer(...)) directly in the argument", fset.Position(a.Pos()), name)
					}
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func calleeName(e ast.Expr) string {
	switch f := e.(type) {
	case *ast.Ident:
		return f.Name
	case *ast.SelectorExpr:
		return f.Sel.Name
	case *ast.IndexExpr: // generic instantiation
		return calleeName(f.X)
	}
	return ""
}

func isUintptrConv(c *ast.CallExpr) bool {
	id, ok := c.Fun.(*ast.Ident)
	return ok && id.Name == "uintptr"
}

// mentionsPointer: the expression takes an address or contains unsafe.Pointer.
func mentionsPointer(e ast.Expr) bool {
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.UnaryExpr:
			if x.Op == token.AND {
				found = true
			}
		case *ast.SelectorExpr:
			if id, ok := x.X.(*ast.Ident); ok && id.Name == "unsafe" && x.Sel.Name == "Pointer" {
				found = true
			}
		}
		return !found
	})
	return found
}

// directives returns the //go: directives of a comment group (CommentGroup.Text drops them).
func directives(g *ast.CommentGroup) string {
	var b strings.Builder
	for _, c := range g.List {
		if strings.HasPrefix(c.Text, "//go:") {
			b.WriteString(c.Text + "\n")
		}
	}
	return b.String()
}
