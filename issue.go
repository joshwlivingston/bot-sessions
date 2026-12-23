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

	"github.com/joshwlivingston/bot-sessions/internal/broker"
	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/issueflags"
	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/spf13/cobra"
)

const draftUsage = `usage: bot-sessions draft "MESSAGE"
       bot-sessions draft --file PATH`

func newDraftCmd(e *env) *cobra.Command {
	var file string
	cmd := &cobra.Command{
		Use:         `draft ("MESSAGE" | --file PATH)`,
		Short:       "open a session that drafts an issue, or a set of linked issues, from a message and files them",
		Long:        "open a session that drafts an issue, or a set of linked issues, from a message and files them\n\nThe session opens in a new tab and worktree, as bot-sessions plan does. bot-sessions approval lets only a session that bot-sessions draft opened file an issue.\n\n" + autoHelp,
		Annotations: withoutApproval(toolsAnnotation("git", "wt", "tmux")),
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			return e.runDraft(file, args, stdout, stderr)
		}),
	}
	cmd.Flags().StringVar(&file, "file", "", "read the message from this file")
	addAgentFlags(cmd, e)
	addAutoFlag(cmd, e, "write plans/N.auto for each issue that the session files")
	return cmd
}

// runDraft reads the message before it opens anything, so a bad argument
// fails before any worktree exists.
func (e *env) runDraft(file string, args []string, stdout, stderr io.Writer) int {
	fail := func(msg string) int {
		fmt.Fprintf(stderr, "bot-sessions draft: %s\n%s\n", msg, draftUsage)
		return 2
	}
	var message string
	switch {
	case file != "" && len(args) > 0:
		return fail("give a message or --file, not both")
	case file == "" && len(args) == 0:
		return fail("give a message or --file")
	case len(args) > 1:
		return fail("quote the message, so it is one argument")
	case file != "":
		data, err := e.checkedFile(e.path(file))
		if err != nil {
			fmt.Fprintf(stderr, "bot-sessions draft: %v\n", err)
			return 1
		}
		message = string(data)
	default:
		message = args[0]
	}
	message = strings.TrimSpace(message)
	if message == "" {
		return fail("the message is empty")
	}
	if !e.preflight("draft", stderr) {
		return 1
	}
	if err := e.draft(message, stdout); err != nil {
		fmt.Fprintf(stderr, "bot-sessions draft: %v\n", err)
		return 1
	}
	return 0
}

// draftsFolder holds the prompt files, in the Git common directory's
// bot-sessions folder. The session wrapper deletes each one after Claude
// Code starts.
const draftsFolder = "drafts"

// draft opens a draft session for message in a new worktree.
func (e *env) draft(message string, stdout io.Writer) error {
	root, err := e.startRoot()
	if err != nil {
		return err
	}
	records, err := e.loadSessions()
	if err != nil {
		return err
	}
	e.indexAgents(records)
	if err := e.requireAgents(e.selectedAgent(0)); err != nil {
		return err
	}
	if err := e.ensureIgnored(root, session.WorktreesFolder, stdout); err != nil {
		return err
	}
	self, err := e.selfPath()
	if err != nil {
		return err
	}
	base, err := e.freshBase(root, e.upstreamRemote(root))
	if err != nil {
		return err
	}
	dir, err := e.sessionsDir(e)
	if err != nil {
		return err
	}
	prompts := filepath.Join(dir, draftsFolder)
	if err := os.MkdirAll(prompts, 0o755); err != nil {
		return err
	}
	n, err := e.reserveDraft(root, prompts, records, message)
	if err != nil {
		return err
	}
	s := opening{Session: session.New(root, n, "draft"), promptFile: filepath.Join(prompts, "draft-"+strconv.Itoa(n)+".md")}
	if e.autoSet {
		s.Auto = append([]string{}, e.autoList...)
	}
	return e.launch(root, self, base, []opening{s}, stdout)
}

// reserveDraft writes prompt to the lowest free draft-n's prompt file in
// the prompts folder, and returns n. A number is free when its worktree
// folder and prompt file are missing and it lacks a record. The file is
// created only when missing, so two drafts at once get different numbers.
func (e *env) reserveDraft(root, prompts string, records []session.Session, prompt string) (int, error) {
	for n := 1; ; n++ {
		name := "draft-" + strconv.Itoa(n)
		dir := session.DraftDir(root, n)
		if slices.ContainsFunc(records, func(r session.Session) bool { return e.samePath(r.Worktree, dir) }) {
			continue
		}
		if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
			if err != nil {
				return 0, err
			}
			continue
		}
		path := filepath.Join(prompts, name+".md")
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return 0, err
		}
		_, err = f.WriteString(prompt)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(path)
			return 0, err
		}
		return n, nil
	}
}

func newIssueCmd(e *env) *cobra.Command {
	var req issueflags.Request
	cmd := &cobra.Command{
		Use:         "issue --title TITLE --body-file FILE [--repo OWNER/REPO] [--label LABEL]... [--blocked-by N]... [--parent N]",
		Short:       "file an issue with its labels, blockers and parent",
		Annotations: toolsAnnotation("gh"),
		RunE: func(cmd *cobra.Command, args []string) error {
			// The approval hook also runs Validate, so the prompt shows what the
			// command files.
			if err := issueflags.Validate(&req, args); err != nil {
				return err
			}
			return runE(func(_ []string, stdout, stderr io.Writer) int {
				return e.runIssue(req, stdout, stderr)
			})(cmd, args)
		},
	}
	cmd.Flags().AddFlagSet(issueflags.NewFlagSet(&req))
	return cmd
}

// defaultRunGh runs gh and returns its output, or an error that holds what
// gh printed to stderr.
func defaultRunGh(e *env, args ...string) ([]byte, error) {
	return e.gh.Output(e.dir, nil, args...)
}

// runIssue files an issue, then links each blocker and the parent. The gh
// calls it makes never reach the approval hook, so the maintainer approves the whole
// issue in the prompt for this one command.
func (e *env) runIssue(req issueflags.Request, stdout, stderr io.Writer) int {
	if denial := session.DenyIssueCreate(e.liveMode); e.liveSession && denial != "" {
		fmt.Fprintln(stderr, denial)
		return 1
	}
	if !e.preflight("issue", stderr) {
		return 1
	}
	repo := req.Repo
	if repo == "" {
		repo = "{owner}/{repo}"
	}
	endpoint := func(r issueflags.Target) string {
		if r.Repo == "" {
			r.Repo = repo
		}
		return "repos/" + r.Repo + "/issues/" + r.Number
	}
	// Every number is checked before the create, so a typo files nothing.
	blockerIDs := make([]string, len(req.Blockers))
	for i, b := range req.Blockers {
		out, err := e.runGh(e, "api", endpoint(b), "--jq", ".id")
		if err != nil {
			fmt.Fprintf(stderr, "bot-sessions issue: blocker %s: %v\n", b, err)
			return 1
		}
		blockerIDs[i] = gh.IssueID(out)
	}
	parent := issueflags.Target{Number: req.Parent}
	if req.Parent != "" {
		if _, err := e.runGh(e, "api", endpoint(parent), "--jq", ".number"); err != nil {
			fmt.Fprintf(stderr, "bot-sessions issue: parent %s: %v\n", parent, err)
			return 1
		}
	}
	// The copy reads every touched issue after the writes, whether they
	// succeeded or failed.
	var touched []copyTarget
	for _, b := range req.Blockers {
		repo := b.Repo
		if repo == "" {
			repo = req.Repo
		}
		touched = append(touched, copyTarget{repo, []int{atoi(b.Number)}})
	}
	if req.Parent != "" {
		touched = append(touched, copyTarget{req.Repo, []int{atoi(req.Parent)}})
	}
	defer func() {
		root, _ := e.startRoot()
		e.afterWrite(stderr, "issue", root, touched)
	}()
	create := []string{"issue", "create"}
	if req.Repo != "" {
		create = append(create, "--repo", req.Repo)
	}
	var body []byte
	if e.approved != nil {
		// The prompt can't show standard input.
		var err error
		if req.BodyFile != "-" {
			body, err = e.checkedFile(e.path(req.BodyFile))
		}
		if req.BodyFile == "-" || err != nil {
			fmt.Fprintln(stderr, broker.ErrChanged)
			return 1
		}
		req.BodyFile = "-"
	}
	create = append(create, "--title", req.Title, "--body-file", req.BodyFile)
	for _, l := range req.Labels {
		create = append(create, "--label", l)
	}
	var out []byte
	var err error
	if e.approved != nil {
		out, err = e.gh.Input(e.dir, bytes.NewReader(body), create...)
	} else {
		out, err = e.runGh(e, create...)
	}
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions issue: gh issue create: %v\n", err)
		return 1
	}
	number, url, ok := gh.CreatedIssue(out)
	if !ok {
		fmt.Fprintf(stderr, "bot-sessions issue: gh issue create printed no issue URL, so nothing was linked: %s\n", strings.TrimSpace(string(out)))
		return 1
	}
	created := issueflags.Target{Number: number}
	touched = append(touched, copyTarget{req.Repo, []int{atoi(number)}})
	fmt.Fprintf(stdout, "created #%s %s\n", created.Number, url)
	mode := os.Getenv(modeEnv)
	if e.liveSession {
		mode = e.liveMode
	}
	if st, ok := session.Lookup(mode); ok && st.FilesIssues() {
		here, err := e.filedHere(url)
		if err != nil {
			fmt.Fprintf(stderr, "bot-sessions issue: warning: checking #%s's repository for bot-sessions N: %v\n", number, err)
		}
		e.markFiled(stderr, number, here)
	}
	code := 0
	failed := func(link string, err error) {
		fmt.Fprintf(stderr, "bot-sessions issue: created #%s, but linking %s failed: %v\n", created.Number, link, err)
		code = 1
	}
	for i, b := range req.Blockers {
		if _, err := e.runGh(e, "api", "--method", "POST", endpoint(created)+"/dependencies/blocked_by", "-F", "issue_id="+blockerIDs[i]); err != nil {
			failed("blocker "+b.String(), err)
		}
	}
	if req.Parent != "" {
		id, err := e.runGh(e, "api", endpoint(created), "--jq", ".id")
		if err == nil {
			_, err = e.runGh(e, "api", "--method", "POST", endpoint(parent)+"/sub_issues", "-F", "sub_issue_id="+gh.IssueID(id))
		}
		if err != nil {
			failed("parent "+parent.String(), err)
		}
	}
	return code
}

// atoi is s as a number, or 0 when s isn't one.
func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

// markFiled records that the draft session filed an issue, which
// bot-sessions wait reads. When here is set, it records the issue's number
// too, which bot-sessions N reads. The session is the one whose worktree
// the broker reports, whichever folder the run tool's dir or -C names.
// Without a live session, it is the session in the folder that bot-sessions
// started in, before any -C option. A failure only warns, because the issue
// already exists.
func (e *env) markFiled(stderr io.Writer, number string, here bool) {
	dir := e.callerDir
	if e.liveWorktree != "" {
		dir = e.liveWorktree
	}
	n, _ := strconv.Atoi(number)
	var auto []string
	found, err := e.updateRecord(dir, func(r *session.Session) {
		session.Draft{Session: r}.MarkFiled(n, here)
		auto = r.Auto
	})
	if err == nil && !found {
		err = fmt.Errorf("no draft session's worktree holds %s", dir)
	}
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions issue: warning: recording the filed issue for bot-sessions wait: %v\n", err)
	}
	if !here || auto == nil {
		return
	}
	root, err := e.startRoot()
	if err == nil {
		err = writeAutoList(root, auto, []int{n})
	}
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions issue: warning: writing plans/%d.auto: %v\n", n, err)
	}
}

// filedHere reports whether url names an issue in the upstream remote's
// repository, whose numbers bot-sessions N reads. An issue that
// --repo filed elsewhere has a number from another sequence.
func (e *env) filedHere(url string) (bool, error) {
	root, err := e.startRoot()
	if err != nil {
		return false, err
	}
	_, repo, err := e.ghRepo(e, root, e.upstreamRemote(root))
	if err != nil {
		return false, err
	}
	return strings.HasPrefix(strings.ToLower(url), "https://"+strings.ToLower(repo)+"/issues/"), nil
}
