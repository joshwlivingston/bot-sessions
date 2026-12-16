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

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/issueflags"
	"github.com/spf13/cobra"
)

// newIssueCmd groups the issue commands. A flag before the subcommand would
// let Cobra find create after it, so the parent parses nothing itself.
func newIssueCmd(e *env) *cobra.Command {
	cmd := &cobra.Command{
		Use:                "issue",
		Short:              "draft and file issues",
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			for _, a := range args {
				if a != "-h" && a != "--help" {
					return errors.New("name a subcommand before its flags, as in bot-sessions issue create --title ...")
				}
			}
			return cmd.Help()
		},
	}
	cmd.AddCommand(newIssueCreateCmd(e), newDraftCmd(e))
	return cmd
}

const draftUsage = `usage: bot-sessions draft "MESSAGE"
       bot-sessions draft --file PATH`

// newDraftCmd builds the draft command. The root and the issue command each
// add a copy, so bot-sessions issue draft keeps working.
func newDraftCmd(e *env) *cobra.Command {
	var file string
	cmd := &cobra.Command{
		Use:         `draft ("MESSAGE" | --file PATH)`,
		Short:       "open a session that drafts an issue, or a set of linked issues, from a message and files them",
		Long:        "open a session that drafts an issue, or a set of linked issues, from a message and files them\n\nThe session opens in a new tab and worktree, as bot-sessions plan does. Guard lets only a session that bot-sessions draft opened file an issue.",
		Annotations: toolsAnnotation("git", "claude", "wt", "tmux"),
		RunE: runE(func(args []string, stdout, stderr io.Writer) int {
			return e.runDraft(file, args, stdout, stderr)
		}),
	}
	cmd.Flags().StringVar(&file, "file", "", "read the message from this file")
	addClaudeArgsFlag(cmd, e)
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
		data, err := os.ReadFile(e.path(file))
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

// draftPrompt is a draft session's first prompt.
func draftPrompt(message string) string {
	return "draft an issue\n\nMessage:\n\n" + message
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
	if err := e.ensureIgnored(root, worktreesFolder, stdout); err != nil {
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
	records, err := e.loadSessions()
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
	n, err := e.reserveDraft(root, prompts, records, draftPrompt(message))
	if err != nil {
		return err
	}
	name := "draft-" + strconv.Itoa(n)
	s := session{
		mode:       "draft",
		name:       fmt.Sprintf("%s/%s (draft)", filepath.Base(root), name),
		dir:        filepath.Join(root, filepath.FromSlash(worktreesFolder), name),
		promptFile: filepath.Join(prompts, name+".md"),
	}
	return e.launch(root, self, base, []session{s}, stdout)
}

// reserveDraft writes prompt to the lowest free draft-n's prompt file in
// the prompts folder, and returns n. A number is free when its worktree
// folder and prompt file are missing and it lacks a record. The file is
// created only when missing, so two drafts at once get different numbers,
// and a prompt kept from a failed start stays as it is.
func (e *env) reserveDraft(root, prompts string, records []sessionRecord, prompt string) (int, error) {
	for n := 1; ; n++ {
		name := "draft-" + strconv.Itoa(n)
		dir := filepath.Join(root, filepath.FromSlash(worktreesFolder), name)
		if slices.ContainsFunc(records, func(r sessionRecord) bool { return e.samePath(r.Worktree, dir) }) {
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

func newIssueCreateCmd(e *env) *cobra.Command {
	var req issueflags.Request
	cmd := &cobra.Command{
		Use:         "create --title TITLE --body-file FILE [--repo OWNER/REPO] [--label LABEL]... [--blocked-by N]... [--parent N]",
		Short:       "file an issue with its labels, blockers and parent",
		Annotations: toolsAnnotation("gh"),
		RunE: func(cmd *cobra.Command, args []string) error {
			// Guard also runs Validate, so the prompt shows what the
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
// calls it makes never reach guard, so the maintainer approves the whole
// issue in the prompt for this one command.
func (e *env) runIssue(req issueflags.Request, stdout, stderr io.Writer) int {
	if !e.preflight("issue create", stderr) {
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
			fmt.Fprintf(stderr, "bot-sessions issue create: blocker %s: %v\n", b, err)
			return 1
		}
		blockerIDs[i] = gh.IssueID(out)
	}
	parent := issueflags.Target{Number: req.Parent}
	if req.Parent != "" {
		if _, err := e.runGh(e, "api", endpoint(parent), "--jq", ".number"); err != nil {
			fmt.Fprintf(stderr, "bot-sessions issue create: parent %s: %v\n", parent, err)
			return 1
		}
	}
	create := []string{"issue", "create"}
	if req.Repo != "" {
		create = append(create, "--repo", req.Repo)
	}
	create = append(create, "--title", req.Title, "--body-file", req.BodyFile)
	for _, l := range req.Labels {
		create = append(create, "--label", l)
	}
	out, err := e.runGh(e, create...)
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions issue create: gh issue create: %v\n", err)
		return 1
	}
	number, url, ok := gh.CreatedIssue(out)
	if !ok {
		fmt.Fprintf(stderr, "bot-sessions issue create: gh issue create printed no issue URL, so nothing was linked: %s\n", strings.TrimSpace(string(out)))
		return 1
	}
	created := issueflags.Target{Number: number}
	fmt.Fprintf(stdout, "created #%s %s\n", created.Number, url)
	if os.Getenv(modeEnv) == "draft" {
		here, err := e.filedHere(url)
		if err != nil {
			fmt.Fprintf(stderr, "bot-sessions issue create: warning: checking #%s's repository for bot-sessions continue: %v\n", number, err)
		}
		e.markFiled(stderr, number, here)
	}
	code := 0
	failed := func(link string, err error) {
		fmt.Fprintf(stderr, "bot-sessions issue create: created #%s, but linking %s failed: %v\n", created.Number, link, err)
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

// markFiled records that the draft session in the folder that bot-sessions
// started in filed an issue, which bot-sessions wait reads. When here is
// set, it records the issue's number too, which bot-sessions continue reads.
// That folder comes before any -C option. A failure only warns, because the
// issue already exists.
func (e *env) markFiled(stderr io.Writer, number string, here bool) {
	dir := e.callerDir
	found, err := e.updateRecord(dir, func(r *sessionRecord) {
		r.Filed = true
		if n, err := strconv.Atoi(number); err == nil && here {
			r.FiledIssues = append(r.FiledIssues, n)
		}
	})
	if err == nil && !found {
		err = fmt.Errorf("no draft session's worktree holds %s", dir)
	}
	if err != nil {
		fmt.Fprintf(stderr, "bot-sessions issue create: warning: recording the filed issue for bot-sessions wait: %v\n", err)
	}
}

// filedHere reports whether url names an issue in the upstream remote's
// repository, whose numbers bot-sessions continue reads. An issue that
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
