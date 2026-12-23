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

	"github.com/joshwlivingston/bot-sessions/internal/claude"
)

// adapters names the package that starts each program.
var adapters = map[string]string{
	"git":      "internal/git",
	"gh":       "internal/gh",
	"claude":   "internal/claude",
	"codex":    "internal/codex",
	"roborev":  "internal/roborev",
	"tmux":     "internal/runner",
	"wt":       "internal/runner",
	"taskkill": "internal/runner",
}

// adapterAllowlist names the functions outside the adapters that may start
// a program, as FILE:FUNCTION, with the reason each one is safe. The program
// may be one that a variable names, or one in adapters.
var adapterAllowlist = map[string]string{
	"internal/gittest/gittest.go:isolate":       "asks git which variables name a repository before any test runs; the git adapter's own tests load internal/gittest, so calling internal/git would form an import cycle",
	"refresh.go:defaultStartRefresher":          "runs bot-sessions itself",
	"session.go:sessionCommand":                 "starts its program through the agent's Command",
	"internal/broker/broker.go:Run":             "runs the session's shell with a command that the maintainer approved",
	"internal/approvalserver/server.go:Program": "runs bot-sessions itself",
	"interrupt_windows.go:sendInterrupt":        "runs bot-sessions itself",
	"queue.go:defaultStartPoller":               "runs bot-sessions itself",
	"session.go:runNext":                        "runs bot-sessions itself",
	"testrun.go:defaultStartDraft":              "runs bot-sessions itself",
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
			if d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".") && slash != "." {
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
// file, at path, that starts a program in adapters outside its adapter and
// outside the functions in adapterAllowlist. A program whose name a variable
// holds counts too, outside the adapters and those functions, because the
// variable may hold one of those programs.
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
			allowed := adapterAllowlist[path+":"+fn] != ""
			switch {
			case !constant && !inAdapter && !allowed:
				violations = append(violations, fmt.Sprintf("%s: exec.%s in %s starts a program that a variable names; start it through its adapter, or add %s:%s to adapterAllowlist with the reason it is safe", pos, sel.Sel.Name, fnName(fn), path, fnName(fn)))
			case constant && adapters[name] != "" && adapters[name] != dir && !allowed:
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
		if pkg, ok := a.X.(*ast.Ident); ok && (pkg.Name == "claude" || pkg.Name == "codex") && a.Sel.Name == "Program" {
			return pkg.Name, true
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
		{"literal git in an allowlisted function", "internal/gittest/gittest.go", `func isolate() { exec.Command("git", "rev-parse") }`, 0},
		{"literal git in another function of an allowlisted file", "internal/gittest/gittest.go", `func f() { exec.Command("git", "rev-parse") }`, 1},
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

// The agent adapters share hook event names and JSON fields.
var claudeFormats = []string{"--settings", "hookSpecificOutput", "hook_event_name", "tool_input", "PreToolUse", "PreSkillShellCommand", "SessionStart", "Stop", "UserPromptSubmit", ".claude/settings.json", ".jsonl"}

// TestClaudeFormats fails when code outside an agent adapter holds a string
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
			if slash == "internal/claude" || slash == "internal/codex" || d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".") && slash != "." {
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

// serialTests names the tests that may skip t.Parallel() without calling
// t.Setenv, as PATH:TEST with PATH relative to the module root, with the
// reason each one runs alone.
var serialTests = map[string]string{
	"internal/approval/describe_test.go:TestDescribeReviewGate":                "swaps the package's findJob",
	"internal/broker/broker_test.go:TestHelperProcess":                         "listens at the test process's broker endpoint, which one broker holds at a time",
	"session_test.go:TestSessionReleasesClaimWhenClaudeFailsToStart":           "runs the session wrapper in the test process, which changes its folder",
	"session_test.go:TestSessionFreshFailureNamesTheRecovery":                  "runs the session wrapper in the test process, which changes its folder",
	"session_test.go:TestDraftSessionKeepsThePromptWhenClaudeFailsToStart":     "runs the session wrapper in the test process, which changes its folder",
	"session_test.go:TestDraftSessionOutsideARepositoryNamesThePrompt":         "runs the session wrapper in the test process, which changes its folder",
	"session_test.go:TestSessionWithoutIssueDropsRecordWhenClaudeFailsToStart": "runs the session wrapper in the test process, which changes its folder",
	"wait_unix_test.go:TestWaitStopsOnInterrupt":                               "sends SIGINT, which reaches every test that waits for it",
	"main_test.go:TestCompleteWritesNothingToStderr":                           "a completion request points os.Stderr at the null device",
	"main_test.go:TestCompleteFlagErrorWritesNothingToStderr":                  "a completion request points os.Stderr at the null device",
}

// TestTestsRunInParallel fails on each t.Chdir call in the module's test
// files, and on each test whose first statement is other than t.Parallel(),
// unless the test calls t.Setenv, itself or through a helper in its folder,
// or serialTests names it. Go holds parallel tests back until every serial
// test ends, so each serial test slows the whole run.
func TestTestsRunInParallel(t *testing.T) {
	t.Parallel()
	fset := token.NewFileSet()
	packages := map[string]map[string]*ast.File{}
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".") && path != "." {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, "_test.go") {
			return nil
		}
		dir := filepath.Dir(path)
		if packages[dir] == nil {
			packages[dir] = map[string]*ast.File{}
		}
		packages[dir][path], err = parser.ParseFile(fset, path, nil, 0)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(packages) < 2 {
		t.Fatalf("found test files in %d folders, want the root and internal/", len(packages))
	}
	for _, dir := range slices.Sorted(maps.Keys(packages)) {
		for _, v := range parallelViolations(fset, packages[dir], serialTests) {
			t.Error(v)
		}
	}
}

// parallelViolations lists each t.Chdir call in files, keyed by file name,
// and each test that skips t.Parallel() without calling t.Setenv, itself or
// through a function in files, or having an entry in serial.
func parallelViolations(fset *token.FileSet, files map[string]*ast.File, serial map[string]string) []string {
	funcs := map[string]*ast.FuncDecl{}
	for _, file := range files {
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Body != nil {
				funcs[fn.Name.Name] = fn
			}
		}
	}
	setenv := map[string]bool{}
	var callsSetenv func(name string) bool
	callsSetenv = func(name string) bool {
		if found, ok := setenv[name]; ok {
			return found
		}
		// A recursive helper reaches itself before its answer is known.
		setenv[name] = false
		found := false
		ast.Inspect(funcs[name].Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return !found
			}
			if isMethodCall(call, "Setenv") {
				found = true
			} else if id, ok := call.Fun.(*ast.Ident); ok && funcs[id.Name] != nil && callsSetenv(id.Name) {
				found = true
			}
			return !found
		})
		setenv[name] = found
		return found
	}
	var found []string
	for _, path := range slices.Sorted(maps.Keys(files)) {
		file := files[path]
		ast.Inspect(file, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok && isMethodCall(call, "Chdir") {
				found = append(found, fmt.Sprintf("%s: t.Chdir changes the folder of every parallel test", fset.Position(call.Pos())))
			}
			return true
		})
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || fn.Body == nil || !strings.HasPrefix(fn.Name.Name, "Test") || fn.Name.Name == "TestMain" {
				continue
			}
			if startsParallel(fn) || callsSetenv(fn.Name.Name) {
				continue
			}
			if _, ok := serial[filepath.ToSlash(path)+":"+fn.Name.Name]; !ok {
				found = append(found, fmt.Sprintf("%s: %s skips t.Parallel()", fset.Position(fn.Pos()), fn.Name.Name))
			}
		}
	}
	return found
}

// startsParallel reports whether fn's first statement calls t.Parallel().
func startsParallel(fn *ast.FuncDecl) bool {
	if len(fn.Body.List) == 0 {
		return false
	}
	expr, ok := fn.Body.List[0].(*ast.ExprStmt)
	if !ok {
		return false
	}
	call, ok := expr.X.(*ast.CallExpr)
	return ok && isMethodCall(call, "Parallel")
}

// isMethodCall reports whether call calls a method named name on a
// variable, as in t.Chdir(dir).
func isMethodCall(call *ast.CallExpr, name string) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != name {
		return false
	}
	_, ok = sel.X.(*ast.Ident)
	return ok
}

func TestParallelViolations(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		{"parallel test", `func TestA(t *testing.T) { t.Parallel(); f() }`, nil},
		{"serial test", `func TestA(t *testing.T) { f(); t.Parallel() }`, []string{"x_test.go:2:1: TestA skips t.Parallel()"}},
		{"empty test", `func TestA(t *testing.T) {}`, []string{"x_test.go:2:1: TestA skips t.Parallel()"}},
		{"t.Setenv", `func TestA(t *testing.T) { t.Setenv("A", "1") }`, nil},
		{"t.Setenv in a helper", `func TestA(t *testing.T) { h(t) }; func h(t *testing.T) { g(t) }; func g(t *testing.T) { t.Setenv("A", "1") }`, nil},
		{"recursive helper", `func TestA(t *testing.T) { h(t) }; func h(t *testing.T) { h(t) }`, []string{"x_test.go:2:1: TestA skips t.Parallel()"}},
		{"listed test", `func TestB(t *testing.T) {}`, nil},
		{"t.Chdir", `func TestA(t *testing.T) { t.Parallel(); t.Chdir("x") }`, []string{"x_test.go:2:42: t.Chdir changes the folder of every parallel test"}},
		{"TestMain", `func TestMain(m *testing.M) {}`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, "x_test.go", "package p\n"+tc.src, 0)
			if err != nil {
				t.Fatal(err)
			}
			got := parallelViolations(fset, map[string]*ast.File{"x_test.go": file}, map[string]string{"x_test.go:TestB": "reason"})
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("violations = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestModelArgs(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		agent, model, effort string
		want                 []string
	}{
		{"claude", "opus", "high", []string{"--model", "opus", "--effort", "high"}},
		{"claude", "opus", "", []string{"--model", "opus"}},
		{"claude", "", "", nil},
		{"codex", "gpt-5", "high", []string{"-m", "gpt-5", "-c", "model_reasoning_effort=high"}},
		{"codex", "gpt-5", "", []string{"-m", "gpt-5"}},
		{"codex", "", "", nil},
	} {
		a, err := agentIn(agentList(claude.Claude{}), tc.agent)
		if err != nil {
			t.Fatal(err)
		}
		if got := a.ModelArgs(tc.model, tc.effort); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s.ModelArgs(%q, %q) = %q, want %q", tc.agent, tc.model, tc.effort, got, tc.want)
		}
	}
}
