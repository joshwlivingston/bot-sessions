package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/spf13/cobra"
)

func newApproveCmd(e *env) *cobra.Command {
	var all bool
	var kinds kindFlags
	const summary = "approve the plan that each named issue's plan session showed last, or every plan session's plan with --all"
	cmd := &cobra.Command{
		Use:         strings.TrimPrefix(approveSynopsis, "bot-sessions "),
		Short:       summary,
		Long:        summary + "\n\n" + approveHelp,
		Annotations: toolsAnnotation("git"),
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			return e.runApprove(all, kinds, args, stdout, stderr)
		}),
	}
	cmd.Flags().BoolVarP(&all, "all", "a", false, "approve every recorded plan session's plan")
	addKindFlags(cmd.Flags(), &kinds)
	return cmd
}

const approveSynopsis = "bot-sessions approve (--all | N...)"

const approveHelp = selectionHelp + " " + prClosesHelp + " --all names every recorded plan session. A plan session writes its plan form to plans/N.json in the main worktree, and bot-sessions render-plan N renders it to plans/N.draft.md. approve refuses a draft that differs from the rendering of plans/N.json. It records the draft's hash in plans/N.approved. The next bot-sessions build or bot-sessions N saves the draft as plans/N.md, unless the draft changed after approval."

const approveUsage = "usage: " + approveSynopsis

func (e *env) runApprove(all bool, kinds kindFlags, args []string, stdout, stderr io.Writer) int {
	sel, code, ok := e.selectIssues(planSelector("approve", approveUsage, kinds), all, args, stdout, stderr)
	if !ok {
		return code
	}
	issues, all := sel.issues, sel.all
	_, err := e.approve(issues, all, true, stdout)
	if err = errors.Join(err, sel.lookupErr); err != nil {
		fmt.Fprintf(stderr, "bot-sessions approve: %v\n", err)
		return 1
	}
	return 0
}

// planSelector selects issues for approve, build and bot-sessions N, whose --all
// and picker cover the recorded plan sessions. They act on recorded
// sessions only, so a recorded number is an issue without a GitHub lookup.
func planSelector(name, usage string, kinds kindFlags) selector {
	return selector{name: name, usage: usage, ownAll: true, candidates: planSessionCandidates, kinds: kinds, recorded: true}
}

// approve records the hash of each plan session's draft among the named
// issues or, with all, among every recorded plan session. With hint, each
// approval names the command that continues the issue. approve returns the
// named issues that lack a recorded plan session.
func (e *env) approve(issues []int, all, hint bool, stdout io.Writer) (missing []int, err error) {
	root, err := e.startRoot()
	if err != nil {
		return nil, err
	}
	records, err := e.loadSessions()
	if err != nil {
		return nil, err
	}
	isPlan := func(n int) bool {
		return slices.ContainsFunc(records, func(r session.Session) bool { return r.Issue == n && r.Mode == "plan" })
	}
	if all {
		for _, r := range records {
			if r.Mode == "plan" && !slices.Contains(issues, r.Issue) {
				issues = append(issues, r.Issue)
			}
		}
		if len(issues) == 0 {
			fmt.Fprintln(stdout, "no plan session is recorded")
			return nil, nil
		}
	}
	// Build must reject unknown agents before approving any draft.
	if !hint {
		if err := e.resolveAgents(records, issues, "build"); err != nil {
			return nil, err
		}
	}
	for _, n := range issues {
		if !isPlan(n) {
			fmt.Fprintf(stdout, "#%d has no recorded plan session\n", n)
			missing = append(missing, n)
			continue
		}
		if err := e.writeAutoFiles([]int{n}); err != nil {
			return missing, err
		}
		data, err := e.checkedFile(filepath.Join(root, filepath.FromSlash(draftFile(n))))
		if errors.Is(err, fs.ErrNotExist) {
			_, err := os.Stat(filepath.Join(root, filepath.FromSlash(planFile(n))))
			switch {
			case err == nil && hint:
				fmt.Fprintf(stdout, "#%d's plan is already saved in %s; next: %s\n", n, planFile(n), e.selfCommand(strconv.Itoa(n)))
			case err == nil:
				fmt.Fprintf(stdout, "#%d's plan is already saved in %s\n", n, planFile(n))
			case errors.Is(err, fs.ErrNotExist):
				fmt.Fprintf(stdout, "#%d's plan session has shown no plan yet: %s is missing\n", n, draftFile(n))
			default:
				return missing, err
			}
			continue
		}
		if err != nil {
			return missing, err
		}
		if err := checkRendered(root, n, draftFile(n), data); err != nil {
			fmt.Fprintf(stdout, "#%d stays unapproved: %v\n", n, err)
			continue
		}
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(approvalFile(n))), []byte(blobHashBytes(data)+"\n"), 0o644); err != nil {
			return missing, err
		}
		if hint {
			fmt.Fprintf(stdout, "approved #%d; next: %s\n", n, e.selfCommand(strconv.Itoa(n)))
		} else {
			fmt.Fprintf(stdout, "approved #%d\n", n)
		}
	}
	return missing, nil
}

// saveApproved renames issue n's draft to its plan file when bot-sessions
// approve recorded the draft's current hash. The plan file takes the
// approval's time, so an issue that changed after approval goes back to
// planning. A draft that changed after approval stays as it is.
func (e *env) saveApproved(root string, n int, stdout io.Writer) error {
	path := func(rel string) string { return filepath.Join(root, filepath.FromSlash(rel)) }
	approval := path(approvalFile(n))
	data, err := os.ReadFile(approval)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	info, err := os.Stat(approval)
	if err != nil {
		return err
	}
	approved := strings.TrimSpace(string(data))
	draft, err := e.checkedFile(path(draftFile(n)))
	if errors.Is(err, fs.ErrNotExist) {
		// Without the draft, the approval can never apply.
		if err := os.Remove(approval); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "#%d's approved plan is gone: %s is missing; removed %s\n", n, draftFile(n), approvalFile(n))
		return nil
	}
	if err != nil {
		return err
	}
	if blobHashBytes(draft) != approved {
		fmt.Fprintf(stdout, "#%d's plan changed after approval; run %s again\n", n, e.selfCommand("approve", strconv.Itoa(n)))
		return nil
	}
	// The form may have changed after approval without a new rendering.
	if err := checkRendered(root, n, draftFile(n), draft); err != nil {
		fmt.Fprintf(stdout, "#%d's approved plan stays unsaved: %v\n", n, err)
		return nil
	}
	plan := path(planFile(n))
	if e.approved != nil {
		if err := os.WriteFile(plan, draft, 0644); err != nil {
			return err
		}
		if _, err := e.checkedFile(path(draftFile(n))); err != nil {
			return err
		}
		if err := os.Remove(path(draftFile(n))); err != nil {
			return err
		}
	} else if err := os.Rename(path(draftFile(n)), plan); err != nil {
		return err
	}
	if err := os.Chtimes(plan, info.ModTime(), info.ModTime()); err != nil {
		return err
	}
	return os.Remove(approval)
}

// checkRendered fails when data, the file at rel in root, differs from the
// rendering of issue n's plan form, or when the form is missing or invalid.
// Comparing with a fresh rendering refuses a hand-written draft, a draft
// edited after rendering, and a draft that a later edit of the form left
// behind.
func checkRendered(root string, n int, rel string, data []byte) error {
	again := "bot-sessions render-plan " + strconv.Itoa(n)
	want, err := renderedPlan(root, n)
	var pathErr *fs.PathError
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("%s is missing; write the plan form there and run %s", planFormFile(n), again)
	case errors.As(err, &pathErr):
		return err
	case err != nil:
		return fmt.Errorf("%s is invalid; fix it and run %s:\n%v", planFormFile(n), again, err)
	}
	if !bytes.Equal(data, want) {
		return fmt.Errorf("%s differs from the rendering of %s; run %s", rel, planFormFile(n), again)
	}
	return nil
}

// planReady reports whether issue n's plan is approved or saved, no
// earlier than changed, the issue's last change. It is approved when
// plans/N.approved holds the draft's hash. It is saved when the draft is
// missing and the plan file exists. stale is true when the plan is approved
// or saved before changed.
func planReady(root string, n int, changed time.Time) (ready, stale bool, err error) {
	saved, ok, err := planSavedTime(root, n)
	if err != nil || !ok {
		return false, false, err
	}
	current := !saved.Before(changed)
	return current, !current, nil
}

// planSavedTime returns when issue n's plan was saved in root: the approval
// file's time when a draft exists and is approved, and else the plan file's
// time. ok is false when the issue lacks a saved plan, or its draft lacks
// an approval.
func planSavedTime(root string, n int) (saved time.Time, ok bool, err error) {
	path := func(rel string) string { return filepath.Join(root, filepath.FromSlash(rel)) }
	file := path(planFile(n))
	draft, err := blobHash(path(draftFile(n)))
	switch {
	case err == nil:
		file = path(approvalFile(n))
		data, err := os.ReadFile(file)
		if errors.Is(err, fs.ErrNotExist) {
			return time.Time{}, false, nil
		}
		if err != nil {
			return time.Time{}, false, err
		}
		if strings.TrimSpace(string(data)) != draft {
			return time.Time{}, false, nil
		}
	case !errors.Is(err, fs.ErrNotExist):
		return time.Time{}, false, err
	}
	info, err := os.Stat(file)
	if errors.Is(err, fs.ErrNotExist) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	return info.ModTime(), true, nil
}
