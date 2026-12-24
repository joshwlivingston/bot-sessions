package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/ghcopy"
)

// answerRead prints the local copy's answer to the gh read in args, as gh
// prints it to a pipe, and returns gh's exit code for it. ok is false when
// gh must answer instead: for a read that ParseRead refuses, for output to
// a terminal, where gh prints another form, and for a repository or item
// that the copy lacks.
func (e *env) answerRead(args []string, stdout io.Writer) (code int, ok bool) {
	rd, ok := gh.ParseRead(args, os.Getenv("GH_REPO"))
	if !ok || e.isTerminal(stdout) || os.Getenv("GH_FORCE_TTY") != "" {
		return 0, false
	}
	root, _ := e.startRoot()
	r, err := e.copyRepos(root)(rd.Repo)
	if err != nil {
		return 0, false
	}
	db, err := e.openCopy()
	if err != nil {
		return 0, false
	}
	defer db.Close()
	if filled, err := db.Filled(r); err != nil || !filled {
		return 0, false
	}
	var out bytes.Buffer
	switch rd.Command {
	case "issue view":
		ok = viewIssue(&out, db, r, rd)
	}
	if !ok {
		return 0, false
	}
	if _, err := stdout.Write(out.Bytes()); err != nil {
		return 1, true
	}
	return code, true
}

// viewIssue prints the issue that rd names as printRawIssuePreview in gh's
// issue view prints it.
func viewIssue(w io.Writer, db *ghcopy.DB, r ghcopy.Repo, rd gh.Read) bool {
	n, _ := strconv.Atoi(rd.Arg)
	it, ok, err := db.Item(r, n)
	if err != nil || !ok || it.IsPR {
		return false
	}
	fmt.Fprintf(w, "title:\t%s\n", it.Title)
	fmt.Fprintf(w, "state:\t%s\n", it.State)
	fmt.Fprintf(w, "author:\t%s\n", it.Author)
	fmt.Fprintf(w, "labels:\t%s\n", strings.Join(ghcopy.SortedLabels(it.Labels), ", "))
	fmt.Fprintf(w, "comments:\t%d\n", it.CommentCount)
	fmt.Fprintf(w, "assignees:\t%s\n", strings.Join(it.Assignees, ", "))
	fmt.Fprintf(w, "projects:\t%s\n", projectList(it.Projects))
	fmt.Fprintf(w, "milestone:\t%s\n", it.Milestone)
	fmt.Fprintf(w, "number:\t%d\n", it.Number)
	fmt.Fprintln(w, "--")
	fmt.Fprintln(w, it.Body)
	return true
}

// projectList names each project with the item's status there, as gh's
// issueProjectList does.
func projectList(projects []gh.Project) string {
	var names []string
	for _, p := range projects {
		status := p.Status
		if status == "" {
			status = "No Status"
		}
		names = append(names, fmt.Sprintf("%s (%s)", p.Title, status))
	}
	return strings.Join(names, ", ")
}
