package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode"
)

// Chinese strings that are data rather than user-visible text (matched against window titles or user input).
var chineseData = map[string]bool{"开发者工具": true, "開發人員工具": true, "屏": true}

var formatVerb = regexp.MustCompile(`%[-+# 0]*(\[\d+\])?[\d.*]*[a-zA-Z%]`)

func hasChinese(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool {
		return unicode.Is(unicode.Han, r) || r >= 0x3000 && r <= 0x303F || r >= 0xFF00 && r <= 0xFFEF
	})
}

// formatArgs returns the verb used for each argument, resolving explicit indexes, so that translations may reorder arguments.
func formatArgs(s string) []string {
	var out []string
	next := 1
	for _, v := range formatVerb.FindAllStringSubmatch(s, -1) {
		if strings.HasSuffix(v[0], "%") {
			continue
		}
		if v[1] != "" {
			next, _ = strconv.Atoi(strings.Trim(v[1], "[]"))
		}
		out = append(out, strconv.Itoa(next)+v[0][len(v[0])-1:])
		next++
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// constString evaluates a string literal or a concatenation of literals.
func constString(e ast.Expr) (string, bool) {
	switch x := e.(type) {
	case *ast.BasicLit:
		if x.Kind == token.STRING {
			s, err := strconv.Unquote(x.Value)
			return s, err == nil
		}
	case *ast.BinaryExpr:
		a, ok1 := constString(x.X)
		b, ok2 := constString(x.Y)
		return a + b, ok1 && ok2 && x.Op == token.ADD
	case *ast.ParenExpr:
		return constString(x.X)
	}
	return "", false
}

// Every user-visible text goes through internal/i18n with both languages and matching format verbs;
// comments and all other strings are in English (strings in tests may be Chinese).
func TestI18nTexts(t *testing.T) {
	fset := token.NewFileSet()
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
			return err
		}
		f, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if err != nil {
			return err
		}
		if filepath.ToSlash(path) != "internal/i18n/i18n.go" { // its package comment shows an example
			for _, g := range f.Comments {
				for _, c := range g.List {
					if hasChinese(c.Text) {
						t.Errorf("%s: comment is not in English", fset.Position(c.Pos()))
					}
				}
			}
		}
		if strings.HasSuffix(path, "_test.go") {
			return nil
		}
		translated := map[ast.Node]bool{} // Chinese halves of the pairs
		pair := func(pos token.Pos, en, zh ast.Expr) {
			if kv, ok := en.(*ast.KeyValueExpr); ok {
				en = kv.Value
			}
			if kv, ok := zh.(*ast.KeyValueExpr); ok {
				zh = kv.Value
			}
			a, ok1 := constString(en)
			b, ok2 := constString(zh)
			switch {
			case !ok1 || !ok2:
				t.Errorf("%s: both texts must be string literals", fset.Position(pos))
			case hasChinese(a):
				t.Errorf("%s: the first text must be English", fset.Position(pos))
			case !slices.Equal(formatArgs(a), formatArgs(b)):
				t.Errorf("%s: format verbs differ: %v and %v", fset.Position(pos), formatArgs(a), formatArgs(b))
			}
			ast.Inspect(zh, func(n ast.Node) bool { translated[n] = true; return true })
		}
		isI18n := func(e ast.Expr, names ...string) bool {
			s, ok := e.(*ast.SelectorExpr)
			if !ok {
				return false
			}
			x, ok := s.X.(*ast.Ident)
			return ok && x.Name == "i18n" && slices.Contains(names, s.Sel.Name)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CallExpr:
				if isI18n(x.Fun, "T", "Error") && len(x.Args) == 2 {
					pair(x.Pos(), x.Args[0], x.Args[1])
				}
			case *ast.CompositeLit:
				switch at := x.Type.(type) {
				case *ast.ArrayType: // []i18n.Text{{En: "en", Zh: "zh"}}
					if isI18n(at.Elt, "Text") {
						for _, e := range x.Elts {
							if c, ok := e.(*ast.CompositeLit); ok && len(c.Elts) == 2 {
								pair(c.Pos(), c.Elts[0], c.Elts[1])
							}
						}
					}
				default:
					if x.Type != nil && isI18n(x.Type, "Text") && len(x.Elts) == 2 {
						pair(x.Pos(), x.Elts[0], x.Elts[1])
					}
				}
			case *ast.BasicLit:
				if x.Kind == token.STRING && !translated[x] {
					if s, err := strconv.Unquote(x.Value); err == nil && hasChinese(s) && !chineseData[s] {
						t.Errorf("%s: Chinese text outside i18n: %q", fset.Position(x.Pos()), s)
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
