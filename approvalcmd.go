package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/approval"
	"github.com/joshwlivingston/bot-sessions/internal/approvalserver"
	"github.com/joshwlivingston/bot-sessions/internal/broker"
	"github.com/joshwlivingston/bot-sessions/internal/chatcheck"
	"github.com/joshwlivingston/bot-sessions/internal/claude"
	"github.com/joshwlivingston/bot-sessions/internal/issuerange"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

func newApprovalCmd(e *env) *cobra.Command {
	cmd := &cobra.Command{
		Use:    "approval",
		Short:  "show a call of the bot-sessions MCP server's run tool in the permission prompt",
		Long:   "show a call of the bot-sessions MCP server's run tool in the permission prompt\n\nClaude Code runs this command as a PreToolUse hook before each call of the run tool. It reads the hook's JSON from standard input.",
		Hidden: true,
		RunE: runE(func(_ []string, stdout, stderr io.Writer) int {
			return approval.Run(e.hookAgent(false), approvalCommands(), e.stdin, stdout, stderr, e.approvalTargets)
		}),
		Annotations: withoutApproval(nil),
	}
	// Without WRAPPER, the server serves a session that bot-sessions didn't
	// open, from the repository's opt-in settings.
	cmd.AddCommand(&cobra.Command{Use: "serve [WRAPPER]", Hidden: true, Args: cobra.MaximumNArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		self, _ := e.selfPath()
		a := serverAgent(agentList(e.claude))
		s := &approvalserver.Server{
			Commands: approvalCommands(),
			Resolve:  e.approvalTargets,
			Rules:    e.ruleText,
			Ask:      serverAsker(a),
			Run:      approvalserver.Program(self),
		}
		if len(args) == 0 {
			return approvalserver.Direct(cmd.Context(), a, self, s)
		}
		return approvalserver.Helper(cmd.Context(), agentList(e.claude), args[0], s)
	}})
	return cmd
}

// serverAgent is the agent in list whose process started this one, or the
// first agent when none did.
func serverAgent(list []agent.Agent) agent.Agent {
	chain, _ := runner.Ancestry(os.Getpid())
	if len(chain) < 2 {
		return list[0]
	}
	return agentOrDefault(list, chain[1].Program())
}

// serverAsker is how the run tool asks the maintainer in a's session.
// Claude Code asks in its permission prompt before the call, and Codex CLI
// shows the server's form.
func serverAsker(a agent.Agent) approvalserver.Asker {
	if a.Name() == claude.Program {
		return approvalserver.Approved
	}
	return approvalserver.Elicit
}

// ruleText returns the text that call, one of rulesCalls, prints in dir.
func (e *env) ruleText(dir, call string) (string, error) {
	if !slices.Contains(rulesCalls(), call) {
		return "", fmt.Errorf("unknown rule call %q", call)
	}
	rules, err := e.sessionRules(dir)
	if err != nil {
		return "", err
	}
	return rules[call], nil
}

// approvalTargets also sets whether the command runs without a prompt. A
// command line with --auto always asks, so an agent can't widen its own
// list. A command line with --skip-check always asks, so an agent can't
// merge past a failed CI check on its own. The plan drafts of approve and
// build stay unchecked when the command runs without a prompt. The title and
// body of submit come from approval.Describe and stay checked.
func (e env) approvalTargets(dir string, args []string) (approval.Targets, error) {
	t, name, flags, err := e.resolveTargets(dir, args)
	if err != nil || slices.ContainsFunc(args, alwaysAsks) {
		return t, err
	}
	if name == "" {
		t.Auto = len(t.Steps) > 0 && !slices.ContainsFunc(t.Steps, func(a approval.Action) bool { return !a.Targets.Auto })
		// An automatic run keeps each issue's last agent, so its step lines
		// name that agent. The approved lines must match the run's.
		if t.Auto && !e.autoRun {
			e.autoRun = true
			again, _, _, err := e.resolveTargets(dir, args)
			if err != nil {
				return t, err
			}
			again.Auto = true
			t = again
		}
	} else {
		e.dir = dir
		if root, err := e.startRoot(); err == nil {
			var autoErr error
			if name == "restart" {
				mode, _ := flags.GetString("mode")
				t.Auto, autoErr = e.restartRunsAuto(root, t.Issues, mode)
			} else {
				t.Auto, autoErr = e.runsAuto(root, name, t.Issues)
			}
			if autoErr != nil {
				t.AutoProblem = autoErr.Error()
			}
		}
	}
	if t.Auto {
		t.Drafts = nil
	}
	return t, nil
}

// alwaysAsks reports whether a command line word is a flag that makes the
// command ask, even when its auto file lists it.
func alwaysAsks(word string) bool {
	for _, flag := range []string{"--auto", "--skip-check"} {
		if word == flag || strings.HasPrefix(word, flag+"=") {
			return true
		}
	}
	return false
}

// resolveTargets also returns the command's name, which is "" for the root
// command, and its parsed flags. Approval cannot run a command's preflight
// or interactive picker. Parse its flags with Cobra and use only the read
// side of its selector.
func (e env) resolveTargets(dir string, args []string) (t approval.Targets, name string, flags *pflag.FlagSet, err error) {
	e.dir = dir
	e.callerDirs = nil
	e.stdinIsTerminal = func() bool { return false }
	cmd, rest, err := newRootCmd(&e, io.Discard, io.Discard).Find(args)
	if err != nil {
		return t, name, flags, err
	}
	cmd.InitDefaultHelpFlag()
	if err := cmd.ParseFlags(rest); err != nil {
		return t, name, flags, err
	}
	flags = cmd.Flags()
	if help, _ := flags.GetBool("help"); help {
		return t, name, flags, nil
	}
	name = cmd.Name()
	// bot-sessions N runs the root command, whose selector has no name.
	next := !cmd.HasParent()
	if next {
		name = ""
	}
	if name == "prune" {
		records, err := e.loadSessions()
		if err != nil {
			return t, name, flags, err
		}
		root, err := e.startRoot()
		if err != nil {
			return t, name, flags, err
		}
		states, err := e.issueStates(root, records)
		if err != nil {
			return t, name, flags, err
		}
		entries, err := e.git.PrunableWorktrees(root)
		if err != nil {
			return t, name, flags, err
		}
		_, _, sessionLabels := e.pruneCandidates(root, records, states)
		t.Labels = pruneLabels(sessionLabels, entries)
		t.Details = strings.Join(t.Labels, "\n")
		return t, name, flags, nil
	}
	all, _ := flags.GetBool("all")
	var kinds kindFlags
	kinds.issuesOnly, _ = flags.GetBool("issues-only")
	kinds.prsOnly, _ = flags.GetBool("prs-only")
	s, ok := selectorFor(name, kinds)
	if !ok {
		// The command selects no issues, so the prompt shows its arguments only.
		return t, name, flags, nil
	}
	if name == "queue" && !queueSelects(cmd, all) {
		return t, name, flags, nil
	}
	var sel selection
	var details strings.Builder
	if all && next {
		sel.all = true
	} else if all {
		cands, err := s.candidates(&e)
		if err != nil {
			return t, name, flags, err
		}
		sel = candidateSelection(true, cands)
	} else {
		if flags.NArg() == 0 {
			return t, name, flags, errors.New("name the issues or use --all")
		}
		items, err := issuerange.ParseArgs(flags.Args(), s.labels)
		if err != nil {
			return t, name, flags, err
		}
		var ok bool
		sel, _, ok = e.selectNumbers(s, items, &details, &details)
		if !ok {
			return t, name, flags, errors.New(strings.TrimSpace(details.String()))
		}
		if sel.lookupErr != nil {
			fmt.Fprintln(&details, "Warning: only recorded issues are available.", sel.lookupErr)
		}
	}
	t.Issues = append([]int{}, sel.issues...)
	t.Labels = sel.labels
	t.Files = make(map[string]string)
	if len(t.Issues) > 0 {
		fmt.Fprintln(&details, "Issues:", refs(t.Issues))
	}
	for _, l := range t.Labels {
		fmt.Fprintln(&details, "Session:", l)
	}
	if next {
		if err := cmd.PreRunE(cmd, flags.Args()); err != nil {
			return t, name, flags, err
		}
		root, err := e.startRoot()
		if err != nil {
			return t, name, flags, err
		}
		var steps []step
		if sel.all {
			records, err := e.loadSessions()
			if err != nil {
				return t, name, flags, err
			}
			steps, _, err = e.nextSteps(root, records)
			if err != nil {
				return t, name, flags, err
			}
		} else {
			mode, _ := flags.GetString("mode")
			var ok bool
			steps, ok = e.issueSteps(sel.issues, sel.labels, mode, &details)
			if !ok {
				return t, name, flags, errors.New(strings.TrimSpace(details.String()))
			}
		}
		if err := e.prepareSteps(steps); err != nil {
			return t, name, flags, err
		}
		for _, step := range steps {
			if step.note != "" {
				continue
			}
			words := step.args
			if step.handOff != "" {
				words = step.pending
				// takeStoppedNext clears this record before the nested command runs.
				e.resolvedHandOffs = append(e.resolvedHandOffs, step.handOff)
			}
			if len(words) == 0 || words[0] != "merge" && !handOffCommand(words[0]) {
				return t, name, flags, errors.New("unrecognized next step")
			}
			targets, err := e.approvalTargets(root, words)
			if err != nil {
				return t, name, flags, err
			}
			line := e.stepLine(step, true)
			t.Steps = append(t.Steps, approval.Action{Dir: root, Args: words, Targets: targets, Prompt: line})
			if t.AutoProblem == "" {
				t.AutoProblem = targets.AutoProblem
			}
			t.Drafts = append(t.Drafts, targets.Drafts...)
			fmt.Fprintln(&details, line)
			if targets.Details != "" {
				fmt.Fprintln(&details, targets.Details)
			}
		}
	}
	if name == "merge" {
		root, remote, err := e.endRemote()
		if err != nil {
			return t, name, flags, err
		}
		numbers := sel.mergeNumbers()
		targets, err := e.fetchMergeTargets(&e, root, remote, numbers)
		if err != nil {
			return t, name, flags, err
		}
		for _, n := range numbers {
			target := targets[n]
			switch {
			case target.IsPR:
			case len(target.OpenPRs) == 1:
				n = target.OpenPRs[0]
			default:
				continue
			}
			if !slices.Contains(t.PRs, n) {
				t.PRs = append(t.PRs, n)
			}
		}
		if len(t.PRs) > 0 {
			fmt.Fprintln(&details, "Pull requests:", refs(t.PRs))
		}
	}
	if name == "approve" || name == "build" {
		root, err := e.startRoot()
		if err != nil {
			return t, name, flags, err
		}
		draft := chatcheck.Draft{Action: "bot-sessions " + name, Repo: e.git.RemoteRepo(root, e.upstreamRemote(root))}
		for _, n := range t.Issues {
			path := filepath.Join(root, filepath.FromSlash(draftFile(n)))
			data, err := os.ReadFile(path)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return t, name, flags, err
			}
			t.Files[path] = string(data)
			if err := checkRendered(root, n, draftFile(n), data); err != nil {
				fmt.Fprintf(&details, "Problem: #%d: %v\n", n, err)
				continue
			}
			fmt.Fprintf(&details, "%s:\n%s\n", draftFile(n), strings.TrimRight(string(data), "\n"))
			draft.Plans = append(draft.Plans, chatcheck.Plan{Path: path, Text: string(data)})
		}
		if len(draft.Plans) > 0 {
			t.Drafts = append(t.Drafts, draft)
		}
	}
	t.Details = strings.TrimSpace(details.String())
	return t, name, flags, nil
}

func (e *env) checkApproval(cmd *cobra.Command) error {
	// A subcommand follows its top-level command's declaration.
	name := ""
	for c := cmd; c.HasParent(); c = c.Parent() {
		name = c.Name()
	}
	// bot-sessions without arguments prints the help and acts on nothing.
	if !cmd.HasParent() && len(e.runArgs) == 0 {
		return nil
	}
	// Cobra adds the completion request commands as it runs, so they lack a
	// declaration. They only print completions.
	if name == cobra.ShellCompRequestCmd || name == cobra.ShellCompNoDescRequestCmd {
		return nil
	}
	// The poller outlives the session that queued its issues, and keeps the
	// session's environment, so it can't reach the session's broker. It
	// continues only the issues that an approved queue command queued.
	if poll, _ := cmd.Flags().GetBool("poll"); cmd.Name() == "queue" && poll {
		return nil
	}
	skip := cmd.Flags().Changed("skip")
	if name != "session" && !approvalCommands()[name].Protected(name, e.runArgs, "setup", skip) {
		return nil
	}
	// A stopped session's hand-off re-enters Cobra in the same process.
	if e.approved != nil {
		if e.samePath(e.approved.Dir, e.dir) && slices.Equal(e.approved.Args, e.runArgs) {
			return nil
		}
		return broker.ErrChanged
	}
	// A session never opens inside another one, whatever its declaration says.
	unprotected := name != "session" && !approvalCommands()[name].Protected(name, e.runArgs, "", skip)
	r, live, err := broker.Invoke(agentList(e.claude), e.dir, e.runArgs, skip, unprotected)
	if name == "gh" && errors.Is(err, broker.ErrApproval) {
		// The shim on a session's PATH runs a plain gh write as bot-sessions
		// gh, so the agent learns which command to call.
		return fmt.Errorf("%w; run bot-sessions %s with the run tool of the bot-sessions MCP server", err, quoteWords(e.runArgs))
	}
	if err != nil {
		return err
	}
	a, mode := r.Action, r.Mode
	e.liveSession, e.liveMode, e.liveWorktree, e.approved = live, mode, r.Worktree, a
	e.autoRun = a != nil && a.Targets.Auto
	if a == nil {
		return nil
	}
	// r.Self is the installed bot-sessions, which a branch build is not.
	if !approval.Matches(*a, approvalCommands(), e.dir, e.runArgs, mode, e.approvalTargets) {
		return broker.ErrChanged
	}
	return nil
}

func (e *env) checkedFile(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if e.approved != nil {
		want, found := e.approved.Targets.Files[path]
		if !found && errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if !found || err != nil || string(b) != want {
			return nil, broker.ErrChanged
		}
	}
	return b, err
}

// queueSelects reports whether a queue command line queues issues. The
// other forms, such as --remove, --refresh and the list, select none.
func queueSelects(cmd *cobra.Command, all bool) bool {
	flags := cmd.Flags()
	for _, name := range []string{"remove", "refresh", "stop", "log", "poll"} {
		if on, _ := flags.GetBool(name); on {
			return false
		}
	}
	return all || flags.NArg() > 0
}

// handOffCommand reports whether a hand-off may start with word. A word
// that names no command, such as the issue number in bot-sessions N, runs
// the root command.
func handOffCommand(word string) bool {
	commands := approvalCommands()
	if c, ok := commands[word]; ok {
		return c.HandOff
	}
	return commands[""].HandOff
}
