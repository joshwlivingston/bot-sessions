package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/approval"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

func runShowArgs(e *env, args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := e.run(append([]string{"show"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestShowSubmit(t *testing.T) {
	t.Parallel()
	e, _, root := submitRepo(t)
	writePRDraft(t, root, 12, "feat: add a\n\nAdds a.\n\nCloses #12.\n")
	code, stdout, stderr := runShowArgs(e, "submit", "12")
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	for _, want := range []string{"Action: bot-sessions submit\n", "\nIssue: #12\nBase: main\nTitle: feat: add a\n\n```\nAdds a.\n\nCloses #12.\n```\n"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout = %q, want it to hold %q", stdout, want)
		}
	}
}

func TestShowIssueRecordsTheDraft(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	e := testEnv(t, dir)
	body := filepath.Join(dir, "body.md")
	writeFile(t, body, "Body text.\n")
	args := []string{"issue", "--repo", "o/r", "--title", "Fix it", "--body-file", body, "--label", "bug", "--blocked-by", "84", "--parent", "135"}
	code, stdout, stderr := runShowArgs(e, args...)
	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	want := "Action: bot-sessions issue\nRepository: o/r\nLabels: bug, bot-sessions\nBlocked by: #84\nParent: #135\nTitle: Fix it\n\n```\nBody text.\n```\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	shown := func() bool {
		drafts, err := approval.ShowDrafts(dir, args, "", approvalCommands(), e.approvalTargets)
		if err != nil {
			t.Fatal(err)
		}
		return approval.ShownDraft(dir)(drafts[0])
	}
	if !shown() {
		t.Error("the draft isn't recorded as shown")
	}
	writeFile(t, body, "Changed body.\n")
	if shown() {
		t.Error("the changed draft is recorded as shown")
	}
}

func TestShowPlan(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"build", "14"}, {"approve", "14"}, {"14"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			t.Parallel()
			e, wt := handOffPlan(t, false)
			if _, err := e.updateRecord(wt, func(r *session.Session) {
				r.TakeNext()
				r.RecordNext([]string{"build", "14"})
			}); err != nil {
				t.Fatal(err)
			}
			plan := writeRendered(t, e.dir, 14, draftFile(14), "Plan")
			code, stdout, stderr := runShowArgs(e, args...)
			if code != 0 || stderr != "" {
				t.Fatalf("exit code = %d, stderr = %q", code, stderr)
			}
			action := "build"
			if args[0] == "approve" {
				action = "approve"
			}
			if want := "Action: bot-sessions " + action + "\n"; !strings.HasPrefix(stdout, want) {
				t.Errorf("stdout = %q, want it to start with %q", stdout, want)
			}
			if !strings.HasSuffix(stdout, "\n\n"+plan) {
				t.Errorf("stdout = %q, want it to end with the plan %q", stdout, plan)
			}
			shown := func() bool {
				drafts, err := approval.ShowDrafts(e.dir, args, "", approvalCommands(), e.approvalTargets)
				if err != nil {
					t.Fatal(err)
				}
				return approval.ShownDraft(e.dir)(drafts[0])
			}
			if !shown() {
				t.Error("the plan isn't recorded as shown")
			}
			writeRendered(t, e.dir, 14, draftFile(14), "Other plan")
			if shown() {
				t.Error("the changed plan is recorded as shown")
			}
		})
	}
}

func TestShowRefusesAStalePlan(t *testing.T) {
	t.Parallel()
	e, wt := handOffPlan(t, false)
	if _, err := e.updateRecord(wt, func(r *session.Session) {
		r.TakeNext()
		r.RecordNext([]string{"build", "14"})
	}); err != nil {
		t.Fatal(err)
	}
	writeRendered(t, e.dir, 14, draftFile(14), "Plan")
	writeFile(t, filepath.Join(e.dir, filepath.FromSlash(planFormFile(14))), planForm("Other plan"))
	code, stdout, stderr := runShowArgs(e, "build", "14")
	if want := "bot-sessions show: bot-sessions build 14 approves a plan that bot-sessions show can't show: #14: plans/14.draft.md differs from the rendering of plans/14.json; run bot-sessions render-plan 14\n"; code != 1 || stdout != "" || stderr != want {
		t.Errorf("show = %d, %q, %q, want 1, \"\", %q", code, stdout, stderr, want)
	}
}

func TestShowRefusesACommandWithoutADraft(t *testing.T) {
	t.Parallel()
	e := testEnv(t, newRepo(t))
	code, stdout, stderr := runShowArgs(e, "draft", "Add the bug label.")
	if want := "bot-sessions show: bot-sessions draft Add the bug label. sends no title, body or plan, so bot-sessions show has nothing to show\n"; code != 1 || stdout != "" || stderr != want {
		t.Errorf("show = %d, %q, %q, want 1, \"\", %q", code, stdout, stderr, want)
	}
}

func TestShowRefusesToMarkALongDraft(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	e := testEnv(t, dir)
	body := filepath.Join(dir, "body.md")
	writeFile(t, body, strings.Repeat("a", approval.MaxShown)+"\n")
	args := []string{"issue", "--repo", "o/r", "--title", "Fix it", "--body-file", body}
	code, stdout, stderr := runShowArgs(e, args...)
	if code != 1 || !strings.Contains(stdout, "Title: Fix it\n") || !strings.Contains(stderr, "so show didn't mark them as shown") {
		t.Fatalf("show = %d, stdout of %d characters, stderr %q; want 1 and the refusal", code, len(stdout), stderr)
	}
	drafts, err := approval.ShowDrafts(dir, args, "", approvalCommands(), e.approvalTargets)
	if err != nil {
		t.Fatal(err)
	}
	if approval.ShownDraft(dir)(drafts[0]) {
		t.Error("the long draft is recorded as shown")
	}
}

func TestShowRefusesADraftThatChangedAfterTheHookShowedIt(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	e := testEnv(t, dir)
	body := filepath.Join(dir, "body.md")
	writeFile(t, body, "Body text.\n")
	args := []string{"issue", "--repo", "o/r", "--title", "Fix it", "--body-file", body}
	e.approved = &approval.Action{Prompt: "Title: Fix it\n\n```\nOld body.\n```\n"}
	var stdout, stderr bytes.Buffer
	if code := e.runShow(args, &stdout, &stderr); code != 1 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "the drafts changed after the hook showed them in chat") {
		t.Errorf("show = %d, %q, %q; want 1 and the changed error", code, stdout.String(), stderr.String())
	}
	drafts, err := approval.ShowDrafts(dir, args, "", approvalCommands(), e.approvalTargets)
	if err != nil {
		t.Fatal(err)
	}
	if approval.ShownDraft(dir)(drafts[0]) {
		t.Error("the changed draft is recorded as shown")
	}
	e.approved.Prompt = approval.ShowText(drafts)
	stdout.Reset()
	if code := e.runShow(args, &stdout, &stderr); code != 0 || !approval.ShownDraft(dir)(drafts[0]) {
		t.Errorf("show with the approved draft = %d, %q; want 0 and the draft recorded", code, stdout.String())
	}
}
