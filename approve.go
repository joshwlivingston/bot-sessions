package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

func newApproveCmd() *cobra.Command {
	var all bool
	const summary = "approve the plan that each named issue's plan session showed last, or every plan session's plan with --all"
	cmd := &cobra.Command{
		Use:         strings.TrimPrefix(approveSynopsis, "bot-sessions "),
		Short:       summary,
		Long:        summary + "\n\n" + approveHelp,
		Annotations: toolsAnnotation("git"),
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			return runApprove(all, args, stdout, stderr)
		}),
	}
	cmd.Flags().BoolVarP(&all, "all", "a", false, "approve every recorded plan session's plan")
	return cmd
}

const approveSynopsis = "bot-sessions approve (--all | N...)"

const approveHelp = "Each N is an issue number. A plan session writes each plan it shows to plans/N.draft.md in the main worktree. approve records the draft's hash in plans/N.approved. The next bot-sessions continue or bot-sessions start saves the draft as plans/N.md, unless the draft changed after approval."

const approveUsage = "usage: " + approveSynopsis

func runApprove(all bool, args []string, stdout, stderr io.Writer) int {
	if all && len(args) > 0 {
		fmt.Fprintf(stderr, "bot-sessions approve: --all can't be used with numbers\n%s\n", approveUsage)
		return 2
	}
	if !all && len(args) == 0 {
		fmt.Fprintf(stderr, "bot-sessions approve: name at least one issue number, or use --all\n%s\n", approveUsage)
		return 2
	}
	var issues []int
	for _, a := range args {
		n, err := strconv.Atoi(a)
		if err != nil || n < 1 {
			fmt.Fprintf(stderr, "bot-sessions approve: %q is not an issue number\n%s\n", a, approveUsage)
			return 2
		}
		if !slices.Contains(issues, n) {
			issues = append(issues, n)
		}
	}
	if !preflight("approve", stderr) {
		return 1
	}
	if err := approve(issues, all, stdout); err != nil {
		fmt.Fprintf(stderr, "bot-sessions approve: %v\n", err)
		return 1
	}
	return 0
}

// approve records the hash of each plan session's draft among the named
// issues or, with all, among every recorded plan session.
func approve(issues []int, all bool, stdout io.Writer) error {
	root, err := startRoot()
	if err != nil {
		return err
	}
	records, err := loadSessions()
	if err != nil {
		return err
	}
	isPlan := func(n int) bool {
		return slices.ContainsFunc(records, func(r sessionRecord) bool { return r.Issue == n && r.Mode == "plan" })
	}
	if all {
		for _, r := range records {
			if r.Mode == "plan" && !slices.Contains(issues, r.Issue) {
				issues = append(issues, r.Issue)
			}
		}
		if len(issues) == 0 {
			fmt.Fprintln(stdout, "no plan session is recorded")
			return nil
		}
	}
	for _, n := range issues {
		if !isPlan(n) {
			fmt.Fprintf(stdout, "#%d has no recorded plan session\n", n)
			continue
		}
		hash, err := blobHash(filepath.Join(root, filepath.FromSlash(draftFile(n))))
		if errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintf(stdout, "#%d's plan session has shown no plan yet: %s is missing\n", n, draftFile(n))
			continue
		}
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(approvalFile(n))), []byte(hash+"\n"), 0o644); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "approved #%d; next: %s\n", n, selfCommand("continue", strconv.Itoa(n)))
	}
	return nil
}
