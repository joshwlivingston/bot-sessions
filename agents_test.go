package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/session"
)

func TestAgentNamed(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	for _, tc := range []struct{ name, want string }{
		{"codex", "codex"},
		{"claude", "claude"},
		{"", "claude"},
	} {
		a, err := e.agentNamed(tc.name)
		if err != nil || a.Name() != tc.want {
			t.Errorf("agentNamed(%q) = %v, %v, want %s", tc.name, a, err, tc.want)
		}
	}
	if a, err := e.agentNamed("other"); a != nil || err == nil || err.Error() != `unknown agent "other"; choose claude or codex` {
		t.Errorf("agentNamed(other) = %v, %v, want the unknown agent error", a, err)
	}
	if err := validateAgent(""); err == nil || err.Error() != `unknown agent ""; choose claude or codex` {
		t.Errorf("validateAgent(\"\") = %v, want the unknown agent error", err)
	}
}

func TestAgentFor(t *testing.T) {
	t.Parallel()
	e := testEnv(t, t.TempDir())
	for _, tc := range []struct{ program, want string }{
		{"codex", "codex"},
		{`C:\tools\Codex.exe`, "codex"},
		{"/usr/bin/claude", "claude"},
		{"claude.exe", "claude"},
		{"fake-claude", "claude"},
	} {
		if got := e.agentFor(tc.program).Name(); got != tc.want {
			t.Errorf("agentFor(%q) = %s, want %s", tc.program, got, tc.want)
		}
		if got := agentName(tc.program); got != tc.want {
			t.Errorf("agentName(%q) = %s, want %s", tc.program, got, tc.want)
		}
	}
}

func TestRecordAgent(t *testing.T) {
	t.Parallel()
	if got := recordAgent("claude"); got != "" {
		t.Errorf("recordAgent(claude) = %q, want \"\"", got)
	}
	if got := recordAgent("codex"); got != "codex" {
		t.Errorf("recordAgent(codex) = %q, want codex", got)
	}
	if got := recordedAgent(""); got != "claude" {
		t.Errorf("recordedAgent(\"\") = %q, want claude", got)
	}
}

func TestCommandsRequireOnlyTheirAgent(t *testing.T) {
	// fakeSetup makes the setup session's agent a stand-in that records its
	// arguments.
	fakeSetup := func(t *testing.T, e *env, agent string) {
		if agent == "codex" {
			installCodexHelper(t)
		} else {
			e.claude.NewCmd = func(ctx context.Context, args ...string) *exec.Cmd {
				return exec.CommandContext(ctx, os.Args[0], args...)
			}
		}
		t.Setenv("BOT_SESSIONS_HELPER", agent+"-args")
		t.Setenv("BOT_SESSIONS_ARGS", filepath.Join(t.TempDir(), "args"))
	}
	type testCase struct {
		name    string
		missing []string
		args    []string
		code    int
		// stderr is text that stderr holds, or "" for a run that names no
		// missing agent.
		stderr  string
		prepare func(t *testing.T, e *env)
	}
	var cases []testCase
	for _, group := range []struct{ agent, other string }{{"codex", "claude"}, {"claude", "codex"}} {
		agent := group.agent
		for _, args := range [][]string{{"setup"}, {"draft", "x"}, {"plan", "14"}, {"doctor"}} {
			tc := testCase{name: agent + " " + args[0], missing: []string{group.other}, args: append(args, "--agent", agent)}
			if args[0] == "setup" {
				tc.prepare = func(t *testing.T, e *env) { fakeSetup(t, e, agent) }
			}
			cases = append(cases, tc)
		}
	}
	both := []string{"claude", "codex"}
	cases = append(cases,
		testCase{name: "status", missing: both, args: []string{"status"}, prepare: func(t *testing.T, e *env) {
			setProjects(t, e, t.TempDir())
			setRepo(t, e, nil, nil)
		}},
		testCase{name: "opt-in", missing: both, args: []string{"opt-in"}},
		testCase{name: "rules", missing: both, args: []string{"rules", "tests"}},
		testCase{name: "approve", missing: both, args: []string{"approve", "14"}, prepare: func(t *testing.T, e *env) {
			addRecord(t, e, session.Session{Issue: 14, Mode: "plan", Worktree: worktreeOf(t, e, 14)})
			writeRendered(t, e.dir, 14, draftFile(14), "Plan")
		}},
		testCase{name: "codex missing", missing: []string{"codex"}, args: []string{"plan", "14", "--agent", "codex"}, code: 1, stderr: "codex is not installed; install it with: "},
		testCase{name: "claude missing", missing: []string{"claude"}, args: []string{"plan", "14", "--agent", "claude"}, code: 1, stderr: "claude is not installed; install it with: "},
	)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := testEnv(t, newStartRepo(t))
			fakeStart(t, e, runtime.GOOS)
			e.lookPath = missingTool(tc.missing...)
			if tc.prepare != nil {
				tc.prepare(t, e)
			}
			var stdout, stderr bytes.Buffer
			code := e.run(tc.args, &stdout, &stderr)
			namesMissing := strings.Contains(stderr.String(), "is not installed")
			if tc.stderr == "" && (code != tc.code || namesMissing) {
				t.Errorf("%q: exit code = %d, stderr = %q, want %d and no missing agent", tc.args, code, stderr.String(), tc.code)
			}
			if tc.stderr != "" && (code != tc.code || !strings.Contains(stderr.String(), tc.stderr)) {
				t.Errorf("%q: exit code = %d, stderr = %q, want %d and %q", tc.args, code, stderr.String(), tc.code, tc.stderr)
			}
		})
	}
}
