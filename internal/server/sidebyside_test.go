package server

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTheTestsRunSideBySide(t *testing.T) {
	t.Parallel()
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset, shared, tests := token.NewFileSet(), map[string]bool{}, []*ast.File{}
	for _, name := range names {
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(name, "_test.go") {
			tests = append(tests, f)
			continue
		}
		for _, d := range f.Decls {
			if g, ok := d.(*ast.GenDecl); ok && g.Tok == token.VAR {
				for _, s := range g.Specs {
					for _, n := range s.(*ast.ValueSpec).Names {
						shared[n.Name] = true
					}
				}
			}
		}
	}
	root := func(e ast.Expr) *ast.Ident {
		for {
			switch x := e.(type) {
			case *ast.SelectorExpr:
				e = x.X
			case *ast.IndexExpr:
				e = x.X
			case *ast.Ident:
				return x
			default:
				return nil
			}
		}
	}
	for _, f := range tests {
		imported := map[string]bool{}
		for _, i := range f.Imports {
			imported[path.Base(strings.Trim(i.Path.Value, `"`))] = true
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok {
				continue
			}
			calls, starts, alone := map[string]bool{}, false, false
			changed := func(e ast.Expr) {
				x := root(e)
				if x == nil || x.Obj != nil {
					return
				}
				if shared[x.Name] {
					t.Errorf("%s: a test changes %s, which every test shares", fset.Position(x.Pos()), x.Name)
				}
				alone = alone || imported[x.Name]
			}
			ast.Inspect(fn, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.AssignStmt:
					for _, l := range x.Lhs {
						changed(l)
					}
				case *ast.IncDecStmt:
					changed(x.X)
				case *ast.CallExpr:
					if len(x.Args) > 0 {
						name, _ := x.Args[0].(*ast.BasicLit)
						starts = starts || name != nil && name.Value == `"docker"`
					}
				case *ast.SelectorExpr:
					on, _ := x.X.(*ast.Ident)
					if on == nil {
						return true
					}
					calls[on.Name+"."+x.Sel.Name] = true
				}
				return true
			})
			alone = alone || calls["t.Setenv"] || calls["cryptotest.SetGlobalRandom"]
			if strings.HasPrefix(fn.Name.Name, "Test") && calls["t.Parallel"] == alone {
				t.Errorf("%s: %s has to run alone: %t, and calls t.Parallel: %t", fset.Position(fn.Pos()), fn.Name.Name, alone, calls["t.Parallel"])
			}
			if (starts || calls["pgtest.Start"]) && !calls["containers.Lock"] {
				t.Errorf("%s: %s starts a container beside another", fset.Position(fn.Pos()), fn.Name.Name)
			}
		}
	}
}

func TestTheServerWaitsAsLongAsBefore(t *testing.T) {
	t.Parallel()
	want := waits{2 * time.Second, 3 * time.Minute, 3 * time.Second, 20, 150 * time.Second, 3 * time.Second, 90 * time.Second, 200 * time.Second}
	if got := *(&Server{}).waiting(); got != want {
		t.Errorf("%+v, want %+v", got, want)
	}
}
