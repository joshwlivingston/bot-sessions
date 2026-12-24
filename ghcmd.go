package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/broker"
	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/ghcopy"
	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/spf13/cobra"
)

const ghSummary = "run gh, and update the local copy with each issue and pull request that a write touched"

const ghHelp = `The local copy of GitHub answers these reads without a network call, and prints what gh prints to a pipe:

- gh issue view N
- gh pr view, with a number, a URL, a branch or OWNER:BRANCH
- gh issue list and gh pr list, with --state and --limit
- gh pr checks, with a number, a URL, a branch or OWNER:BRANCH, when every check on the head is a GitHub Actions check run. It exits 1 when a check failed and 8 when a check is pending
- gh run view ID --log-failed, for a run whose log the copy saved

The copy leaves projects out, so the projects line stays empty. gh answers instead when the read has --json, --jq, --web, --comments or another flag, when standard output is a terminal or GH_FORCE_TTY is set, when the background refresh is stopped, when a branch's newest pull request is closed or merged, and when the copy lacks the repository, the issue or the pull request.

gh runs each other command on the read list as it is. A command off the read list counts as a write. In a session, a write runs only through the run tool of the bot-sessions MCP server, which asks the maintainer first, and gh reads the approved file on standard input. After a write, whether it succeeded or failed, bot-sessions gh reads into the local copy each issue and pull request that the write touched, and each blocker, sub-issue, parent and closed issue that linked to them before or after the write.

bot-sessions gh -h prints this help, and bot-sessions gh issue -h prints gh's help.`

func newGhCmd(e *env) *cobra.Command {
	cmd := &cobra.Command{
		Use:                "gh [ARGS...]",
		Short:              ghSummary,
		Long:               ghSummary + "\n\n" + ghHelp,
		Annotations:        withoutApproval(toolsAnnotation("gh")),
		DisableFlagParsing: true,
	}
	cmd.RunE = runE(func(args []string, stdout, stderr io.Writer) int {
		// Flag parsing is off, so every other flag reaches gh.
		if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
			if err := cmd.Help(); err != nil {
				fmt.Fprintf(stderr, "bot-sessions gh: %v\n", err)
				return 1
			}
			return 0
		}
		return e.runGhCommand(args, stdout, stderr)
	})
	return cmd
}

// runGhCommand runs gh with args, and returns gh's exit code. After a write,
// whether it succeeded or failed, the local copy reads each issue and pull
// request that the write touched, and each one that they linked before or
// after the write, because a new or removed link changes both ends.
func (e *env) runGhCommand(args []string, stdout, stderr io.Writer) int {
	w := gh.ParseWrite(args, os.Getenv("GH_REPO"))
	if !w.IsWrite {
		if code, ok := e.answerRead(args, stdout); ok {
			return code
		}
		return e.passGh(args, e.stdin, stdout, stderr)
	}
	if denial := session.DenyIssueCreate(e.liveMode); e.liveSession && denial != "" && w.Command == "issue create" {
		fmt.Fprintln(stderr, denial)
		return 1
	}
	stdin := e.stdin
	if e.approved != nil && len(w.Files) > 0 {
		// gh gets the approved bytes on standard input, so a file that
		// changes after the prompt never reaches GitHub. The prompt can't
		// show standard input, and gh reads only one.
		f := w.Files[0]
		var data []byte
		var err error
		if f.Path != "-" && len(w.Files) == 1 {
			data, err = e.checkedFile(e.path(f.Path))
		}
		if f.Path == "-" || len(w.Files) > 1 || err != nil {
			fmt.Fprintln(stderr, broker.ErrChanged)
			return 1
		}
		args = slices.Clone(args)
		args[f.Index] = f.Prefix + "-"
		stdin = bytes.NewReader(data)
	}
	root, _ := e.startRoot()
	var numbers []int
	for _, n := range w.Numbers {
		numbers = append(numbers, atoi(n))
	}
	if w.CurrentPR || w.PRBranch != "" {
		view := []string{"pr", "view"}
		if w.PRBranch != "" {
			view = append(view, w.PRBranch)
		}
		view = append(view, "--json", "number", "--jq", ".number")
		if w.Repo != "" {
			view = append(view, "--repo", w.Repo)
		}
		out, err := e.runGh(e, view...)
		if n, convErr := strconv.Atoi(strings.TrimSpace(string(out))); err == nil && convErr == nil {
			numbers = append(numbers, n)
		} else {
			fmt.Fprintf(stderr, "bot-sessions gh: warning: reading the pull request's number: %v\n", errors.Join(err, convErr))
		}
	}
	before := e.linkedTargets(stderr, root, w.Repo, numbers)
	var printed bytes.Buffer
	out := stdout
	if w.Created {
		out = io.MultiWriter(stdout, &printed)
	}
	code := e.passGh(args, stdin, out, stderr)
	if n, _, ok := gh.CreatedIssue(printed.Bytes()); ok {
		numbers = append(numbers, atoi(n))
	}
	if len(numbers) == 0 {
		return code
	}
	e.afterWrite(stderr, "gh", root, []copyTarget{{w.Repo, numbers}})
	var linked []copyTarget
	for _, t := range append(before, e.linkedTargets(stderr, root, w.Repo, numbers)...) {
		if !slices.ContainsFunc(linked, func(l copyTarget) bool { return l.repo == t.repo && slices.Equal(l.numbers, t.numbers) }) {
			linked = append(linked, t)
		}
	}
	if len(linked) > 0 {
		e.afterWrite(stderr, "gh", root, linked)
	}
	return code
}

// passGh runs gh with args, connected to stdin, stdout and stderr, and
// returns gh's exit code.
func (e *env) passGh(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	err := e.gh.Pass(e.dir, stdin, stdout, stderr, args...)
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &exit):
		return exit.ExitCode()
	}
	fmt.Fprintf(stderr, "bot-sessions gh: %v\n", err)
	return 1
}

// linkedTargets lists the blockers, sub-issues, parent and closed issues
// that the local copy holds for numbers in repo. A failure to read the copy
// only warns, because the write runs either way.
func (e *env) linkedTargets(stderr io.Writer, root, repo string, numbers []int) []copyTarget {
	if len(numbers) == 0 {
		return nil
	}
	r, err := e.copyRepos(root)(repo)
	if err != nil {
		// The update of the touched numbers warns with the same error.
		return nil
	}
	db, err := e.openCopy()
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions gh: warning: reading the local copy: %v\n", err)
		return nil
	}
	defer db.Close()
	var targets []copyTarget
	for _, n := range numbers {
		it, ok, err := db.Item(r, n)
		if err != nil {
			fmt.Fprintf(stderr, "bot-sessions gh: warning: reading #%d from the local copy: %v\n", n, err)
			continue
		}
		if !ok {
			continue
		}
		refs := append(append(append([]ghcopy.Ref{}, it.BlockedBy...), it.SubIssues...), it.Closes...)
		if it.Parent != nil {
			refs = append(refs, *it.Parent)
		}
		for _, ref := range refs {
			name := ref.Repository.NameWithOwner
			if name == "" {
				name = r.Name
			}
			targets = append(targets, copyTarget{r.Host + "/" + name, []int{ref.Number}})
		}
	}
	return targets
}
