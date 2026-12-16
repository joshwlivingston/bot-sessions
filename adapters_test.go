package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// adapters names the package that starts each program.
var adapters = map[string]string{
	"git":      "internal/git",
	"gh":       "internal/gh",
	"claude":   "internal/claude",
	"roborev":  "internal/roborev",
	"tmux":     "internal/runner",
	"wt":       "internal/runner",
	"taskkill": "internal/runner",
}

// adapterAllowlist names the functions outside the adapters that may start
// a program whose name a variable holds, as FILE:FUNCTION, with the reason
// each one is safe.
var adapterAllowlist = map[string]string{
	"session.go:sessionCommand":          "sends claude.Program to e.claude.Cmd first",
	"interrupt_windows.go:sendInterrupt": "runs bot-sessions itself",
	"session.go:runNext":                 "runs bot-sessions itself",
}

// TestAdapters fails when code outside an adapter starts git, gh, claude,
// roborev, tmux, wt or taskkill with exec.Command or exec.CommandContext.
func TestAdapters(t *testing.T) {
	t.Parallel()
	fset := token.NewFileSet()
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		slash := filepath.ToSlash(path)
		if d.IsDir() {
			// citest picks CI runs, and bot-sessions never runs it.
			if slash == "internal/cmd/citest" || d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".") && slash != "." {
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
		for _, v := range adapterViolations(fset, slash, file) {
			t.Error(v)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// adapterViolations lists each exec.Command or exec.CommandContext call in
// file, at path, that starts a program in adapters outside its adapter. A
// program whose name a variable holds counts too, outside the adapters and
// the functions in adapterAllowlist, because the variable may hold one of
// those programs.
func adapterViolations(fset *token.FileSet, path string, file *ast.File) []string {
	dir := filepath.ToSlash(filepath.Dir(path))
	inAdapter := slices.Contains(slices.Collect(maps.Values(adapters)), dir)
	var violations []string
	check := func(fn string, node ast.Node) {
		ast.Inspect(node, func(n ast.Node) bool {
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
			pos := fset.Position(call.Pos())
			name, constant := programName(arg)
			switch {
			case !constant && !inAdapter && adapterAllowlist[path+":"+fn] == "":
				violations = append(violations, fmt.Sprintf("%s: exec.%s in %s starts a program that a variable names; start it through its adapter, or add %s:%s to adapterAllowlist with the reason it is safe", pos, sel.Sel.Name, fnName(fn), path, fnName(fn)))
			case constant && adapters[name] != "" && adapters[name] != dir:
				violations = append(violations, fmt.Sprintf("%s: exec.%s starts %s; call %s instead", pos, sel.Sel.Name, name, adapters[name]))
			}
			return true
		})
	}
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			check(d.Name.Name, d)
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				if vs, ok := spec.(*ast.ValueSpec); ok && len(vs.Names) > 0 {
					check(vs.Names[0].Name, vs)
				}
			}
		}
	}
	return violations
}

// fnName is how a violation names the function fn, which is empty for code
// outside every function.
func fnName(fn string) string {
	if fn == "" {
		return "package-level code"
	}
	return fn
}

// programName is the program that arg names, and whether arg is a constant:
// a string literal, or claude.Program.
func programName(arg ast.Expr) (string, bool) {
	switch a := arg.(type) {
	case *ast.BasicLit:
		if a.Kind == token.STRING {
			name, _ := strconv.Unquote(a.Value)
			return name, true
		}
	case *ast.SelectorExpr:
		if pkg, ok := a.X.(*ast.Ident); ok && pkg.Name == "claude" && a.Sel.Name == "Program" {
			return "claude", true
		}
	}
	return "", false
}

func TestAdapterViolations(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, path, src string
		want            int
	}{
		{"literal gh outside an adapter", "status.go", `func f() { exec.Command("gh", "pr", "list") }`, 1},
		{"variable outside an adapter", "status.go", `func f(name string) { exec.Command(name) }`, 1},
		{"variable in a package-level func literal", "status.go", `var f = func(name string) { exec.CommandContext(ctx, name) }`, 1},
		{"allowlisted function", "session.go", `func sessionCommand(name string) { exec.Command(name) }`, 0},
		{"allowlisted name in another file", "internal/foo/foo.go", `func sessionCommand(name string) { exec.Command(name) }`, 1},
		{"call inside internal/gh", "internal/gh/gh.go", `func f(name string) { exec.Command("gh"); exec.Command(name) }`, 0},
		{"literal program without an adapter", "remotes.go", `func f() { exec.Command("ssh", "-G", "x") }`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, tc.path, "package p\n"+tc.src, 0)
			if err != nil {
				t.Fatal(err)
			}
			if got := adapterViolations(fset, tc.path, file); len(got) != tc.want {
				t.Errorf("violations = %q, want %d", got, tc.want)
			}
		})
	}
}

// claudeFormats lists string literals that only Claude Code's formats use.
var claudeFormats = []string{"--settings", "hookSpecificOutput", "hook_event_name", "tool_input", "PreToolUse", "PreSkillShellCommand", "SessionStart", "Stop", "UserPromptSubmit", ".claude/settings.json", ".jsonl"}

// TestClaudeFormats fails when code outside internal/claude holds a string
// literal that names one of Claude Code's flags, settings, hook fields or
// transcript files. It matches whole literals, because help text names
// .claude/settings.json and PreToolUse for people to read.
func TestClaudeFormats(t *testing.T) {
	t.Parallel()
	fset := token.NewFileSet()
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		slash := filepath.ToSlash(path)
		if d.IsDir() {
			if slash == "internal/claude" || d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".") && slash != "." {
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
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			value, err := strconv.Unquote(lit.Value)
			if err != nil {
				return true
			}
			// A struct tag decodes a field by its JSON name.
			if name, _, _ := strings.Cut(reflect.StructTag(value).Get("json"), ","); name != "" {
				value = name
			}
			if slices.Contains(claudeFormats, value) || strings.HasPrefix(value, "--remote-control") {
				t.Errorf("%s: %q is Claude Code's format; move the code into internal/claude", fset.Position(lit.Pos()), value)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
