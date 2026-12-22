package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/planform"
)

// planForm is a valid plan form whose single step's title is title.
func planForm(title string) string {
	return `{"branch": "feat/x", "steps": [{"title": "` + title + `", "do": ["Change x."], "verify": ["Run x."]}]}`
}

// renderedForm is issue n's rendering of planForm(title).
func renderedForm(n int, title string) string {
	return string(planform.Render(n, planform.Form{Branch: "feat/x", Steps: []planform.Step{{Title: title, Do: []string{"Change x."}, Verify: []string{"Run x."}}}}))
}

// writeRendered writes planForm(title) as issue n's plan form in dir, the
// main worktree, and its rendering to rel. It returns the rendering.
func writeRendered(t *testing.T, dir string, n int, rel, title string) string {
	t.Helper()
	writeFile(t, filepath.Join(dir, filepath.FromSlash(planFormFile(n))), planForm(title))
	rendered := renderedForm(n, title)
	writeFile(t, filepath.Join(dir, filepath.FromSlash(rel)), rendered)
	return rendered
}

// renderPlan writes form as issue n's plan form in dir, the main worktree,
// and renders it as the draft with bot-sessions render-plan.
func renderPlan(t *testing.T, e *env, dir string, n int, form string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "plans"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "plans", strconv.Itoa(n)+".json"), form)
	var stdout, stderr bytes.Buffer
	if code := e.run([]string{"render-plan", strconv.Itoa(n)}, &stdout, &stderr); code != 0 {
		t.Fatalf("render-plan %d: exit code = %d, stderr:\n%s", n, code, stderr.String())
	}
}

func TestRenderPlan(t *testing.T) {
	t.Parallel()
	dir := newStartRepo(t)
	e := testEnv(t, dir)
	if err := os.MkdirAll(filepath.Join(dir, "plans"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "plans", "7.json"), planForm("Change x"))
	var stdout, stderr bytes.Buffer
	if code := e.run([]string{"render-plan", "7"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, stderr.String())
	}
	want := "# Plan for #7\n\nBranch: `feat/x`\n\n## 1. Change x\n\nDo:\n\n- Change x.\n\nVerify:\n\n- Run x.\n"
	if stdout.String() != want {
		t.Errorf("stdout = %q, want %q", stdout.String(), want)
	}
	if got := readFile(t, filepath.Join(dir, "plans", "7.draft.md")); got != want {
		t.Errorf("draft = %q, want %q", got, want)
	}

	writeFile(t, filepath.Join(dir, "plans", "7.json"), `{"branch": "feat/x", "steps": [{"title": "Change x", "do": ["Change x."]}]}`)
	stdout.Reset()
	stderr.Reset()
	if code := e.run([]string{"render-plan", "7"}, &stdout, &stderr); code != 1 {
		t.Errorf("invalid form: exit code = %d, want 1", code)
	}
	wantErr := "bot-sessions render-plan: plans/7.json is invalid:\nsteps[0].verify: add at least one bullet\n"
	if stderr.String() != wantErr || stdout.Len() != 0 {
		t.Errorf("invalid form: stdout = %q, stderr = %q, want stderr %q", stdout.String(), stderr.String(), wantErr)
	}
	if got := readFile(t, filepath.Join(dir, "plans", "7.draft.md")); got != want {
		t.Errorf("invalid form: draft = %q, want it unchanged as %q", got, want)
	}
	assertNoTempFiles(t, filepath.Join(dir, "plans"))

	for _, c := range []struct{ name, form, want string }{
		{"malformed form", `{"branch": `, "bot-sessions render-plan: plans/7.json is invalid:\nunexpected EOF\n"},
		{"unknown field", `{"branch": "b", "notes": "n"}`, "bot-sessions render-plan: plans/7.json is invalid:\njson: unknown field \"notes\"\n"},
	} {
		writeFile(t, filepath.Join(dir, "plans", "7.json"), c.form)
		stdout.Reset()
		stderr.Reset()
		if code := e.run([]string{"render-plan", "7"}, &stdout, &stderr); code != 1 || stderr.String() != c.want {
			t.Errorf("%s: exit code = %d, stderr = %q, want 1 and %q", c.name, code, stderr.String(), c.want)
		}
	}
	stderr.Reset()
	if code := e.run([]string{"render-plan", "8"}, &stdout, &stderr); code != 1 || !strings.HasPrefix(stderr.String(), "bot-sessions render-plan: open ") || !strings.Contains(stderr.String(), "8.json") {
		t.Errorf("missing form: exit code = %d, stderr = %q, want 1 and the open error", code, stderr.String())
	}
}
