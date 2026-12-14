package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// adapters names the package that starts each program.
var adapters = map[string]string{
	"git":     "internal/git",
	"gh":      "internal/gh",
	"claude":  "internal/claude",
	"roborev": "internal/roborev",
}

// TestAdapters fails when code outside an adapter starts git, gh, claude
// or roborev with exec.Command or exec.CommandContext.
func TestAdapters(t *testing.T) {
	fset := token.NewFileSet()
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		slash := filepath.ToSlash(path)
		if d.IsDir() {
			if slash == "internal/cmd/changelog" || slash == "testdata" || strings.HasPrefix(d.Name(), ".") && slash != "." {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || (sel.Sel.Name != "Command" && sel.Sel.Name != "CommandContext") {
				return true
			}
			if pkg, ok := sel.X.(*ast.Ident); !ok || pkg.Name != "exec" {
				return true
			}
			arg := call.Args[0]
			if sel.Sel.Name == "CommandContext" {
				if len(call.Args) < 2 {
					return true
				}
				arg = call.Args[1]
			}
			lit, ok := arg.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			name, _ := strconv.Unquote(lit.Value)
			adapter, ok := adapters[name]
			if !ok || filepath.ToSlash(filepath.Dir(path)) == adapter {
				return true
			}
			t.Errorf("%s: exec.%s starts %s; call %s instead", fset.Position(call.Pos()), sel.Sel.Name, name, adapter)
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
