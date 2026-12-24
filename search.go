package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/ghcopy"
	"github.com/spf13/cobra"
)

func newSearchCmd(e *env) *cobra.Command {
	var opts searchOptions
	const summary = "list issues or pull requests that match keywords, from the local copy of GitHub"
	cmd := &cobra.Command{
		Use:         strings.TrimPrefix(searchUsage, "bot-sessions "),
		Short:       summary,
		Long:        summary + "\n\n" + searchHelp,
		Annotations: withoutApproval(nil),
	}
	cmd.RunE = runE(func(args []string, stdout, stderr io.Writer) int {
		return e.runSearch(opts, args, stdout, stderr)
	})
	flags := cmd.Flags()
	flags.StringVarP(&opts.state, "state", "s", "all", "list items in this state: open, closed or all")
	flags.BoolVar(&opts.prs, "prs", false, "list pull requests instead of issues")
	flags.StringArrayVar(&opts.noLabels, "no-label", nil, "leave out items with this label, ignoring case; repeat it for more")
	return cmd
}

const searchUsage = "bot-sessions search [--state open|closed|all] [--prs] [--no-label LABEL]... [KEYWORD...]"

const searchHelp = `search lists this repository's issues, or its pull requests with --prs, newest first. Each KEYWORD must appear, ignoring case, in an item's title, body or one of its comments. Without KEYWORD, search lists every item in the state. With --no-label, search leaves out each item that has LABEL, ignoring case.

Each issue gets one line with its number, state and title, and then a line each for its parent, its blockers and its sub-issues, with their states. Each pull request gets one line with its number, state and title, and then a line for the issues that it closes.

search reads only the local copy of GitHub and the files in the clone, and starts no other program. The background refresh reads GitHub. search exits 2 on a usage error.`

type searchOptions struct {
	state    string
	prs      bool
	noLabels []string
}

func (e *env) runSearch(opts searchOptions, args []string, stdout, stderr io.Writer) int {
	e.localOnly = true
	switch opts.state {
	case "open", "closed", "all":
	default:
		fmt.Fprintf(stderr, "bot-sessions search: --state: %q is not open, closed or all\nusage: %s\n", opts.state, searchUsage)
		return 2
	}
	root, err := e.startRoot()
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions search: %v\n", err)
		return 1
	}
	type found struct {
		repo  string
		items []ghcopy.Item
	}
	f, err := withCopy(e, root, e.upstreamRemote(root), func(db *ghcopy.DB, r ghcopy.Repo) (found, error) {
		items, err := db.Search(r, args, opts.state, opts.prs, opts.noLabels)
		return found{r.Name, items}, err
	})
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions search: %v\n", err)
		return 1
	}
	if len(f.items) == 0 {
		kind := "issue"
		if opts.prs {
			kind = "pull request"
		}
		fmt.Fprintf(stderr, "bot-sessions search: found no %s\n", kind)
		return 0
	}
	for _, it := range f.items {
		fmt.Fprintf(stdout, "#%d %s %s\n", it.Number, it.State, it.Title)
		if it.Parent != nil {
			fmt.Fprintf(stdout, "  Parent: %s\n", infoRef(*it.Parent, f.repo))
		}
		writeRefLine(stdout, "Blocked by", it.BlockedBy, f.repo)
		writeRefLine(stdout, "Sub-issues", it.SubIssues, f.repo)
		writeRefLine(stdout, "Closes", it.Closes, f.repo)
	}
	return 0
}

// writeRefLine writes one indented line that names each reference, when
// there are any.
func writeRefLine(w io.Writer, heading string, refs []gh.IssueRef, repo string) {
	if len(refs) == 0 {
		return
	}
	names := make([]string, len(refs))
	for i, ref := range refs {
		names[i] = infoRef(ref, repo)
	}
	fmt.Fprintf(w, "  %s: %s\n", heading, strings.Join(names, ", "))
}
