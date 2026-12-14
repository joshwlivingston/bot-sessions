package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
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

// TestAdapters fails when code outside an adapter starts git, gh, claude,
// roborev, tmux, wt or taskkill with exec.Command or exec.CommandContext.
func TestAdapters(t *testing.T) {
	fset := token.NewFileSet()
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		slash := filepath.ToSlash(path)
		if d.IsDir() {
			// changelog cuts releases and citest picks CI runs. bot-sessions
			// never runs them.
			if slash == "internal/cmd/changelog" || slash == "internal/cmd/citest" || d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".") && slash != "." {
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
			name := programName(arg)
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

// programName is the program that arg names: a string literal, or
// claude.Program.
func programName(arg ast.Expr) string {
	switch a := arg.(type) {
	case *ast.BasicLit:
		if a.Kind == token.STRING {
			name, _ := strconv.Unquote(a.Value)
			return name
		}
	case *ast.SelectorExpr:
		if pkg, ok := a.X.(*ast.Ident); ok && pkg.Name == "claude" && a.Sel.Name == "Program" {
			return "claude"
		}
	}
	return ""
}

// claudeFormats lists string literals that only Claude Code's formats use.
var claudeFormats = []string{"--settings", "hookSpecificOutput", "hook_event_name", "tool_input", "PreToolUse", "PreSkillShellCommand", "SessionStart", "Stop", ".claude/settings.json", ".jsonl"}

// TestClaudeFormats fails when code outside internal/claude holds a string
// literal that names one of Claude Code's flags, settings, hook fields or
// transcript files. It matches whole literals, because help text names
// .claude/settings.json and PreToolUse for people to read.
func TestClaudeFormats(t *testing.T) {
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
