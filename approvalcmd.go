package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/approval"
	"github.com/joshwlivingston/bot-sessions/internal/broker"
	"github.com/joshwlivingston/bot-sessions/internal/codex"
	"github.com/joshwlivingston/bot-sessions/internal/issuerange"
	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/spf13/cobra"
)

func newApprovalCmd(e *env) *cobra.Command {
	cmd := &cobra.Command{
		Use:    "approval",
		Short:  "show a bot-sessions command in the permission prompt",
		Long:   "show a bot-sessions command in the permission prompt\n\nClaude Code runs this command as a PreToolUse hook. It reads the hook's JSON from standard input.",
		Hidden: true,
		RunE: runE(func(_ []string, stdout, stderr io.Writer) int {
			return approval.Run(e.hookAgent(false), e.stdin, stdout, stderr, e.approvalTargets)
		}),
	}
	cmd.AddCommand(&cobra.Command{Use: "serve WRAPPER", Hidden: true, Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		self, _ := e.selfPath()
		return codex.Helper(cmd.Context(), agentList(e.claude), args[0], self, e.approvalTargets)
	}}, &cobra.Command{Use: "run REFERENCE", Hidden: true, Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		code, err := broker.Run(agentList(e.claude), args[0], e.dir)
		if err == nil && code != 0 {
			return exitCodeError{code}
		}
		return err
	}})
	cmd.AddCommand(&cobra.Command{Use: "context SLOTS HASH", Hidden: true, Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		rules, err := e.sessionRules(e.dir)
		if err != nil {
			return err
		}
		if len(args[0]) != len(rulesCalls()) {
			return errors.New("invalid session rule selection")
		}
		text := ruleContext(rules, args[0])
		if fmt.Sprintf("%x", sha256.Sum256([]byte(text))) != args[1] {
			return errors.New("session rules changed during startup, restart the session")
		}
		return codex.WriteContext(cmd.OutOrStdout(), text)
	}})
	return cmd
}

func ruleContext(rules map[string]string, slots string) string {
	var parts []string
	for i, call := range rulesCalls() {
		if slots[i] == '1' {
			parts = append(parts, rules[call])
		}
	}
	return strings.Join(parts, "\n")
}

func contextCommand(self string, rules map[string]string) string {
	program := codex.HookProgram(self)
	var slots strings.Builder
	for _, call := range rulesCalls() {
		if rules[call] != "" {
			slots.WriteByte('1')
		} else {
			slots.WriteByte('0')
		}
	}
	text := ruleContext(rules, slots.String())
	return fmt.Sprintf("%s approval context %s %x", program, slots.String(), sha256.Sum256([]byte(text)))
}

// Approval cannot run a command's preflight or interactive picker. Parse
// its flags with Cobra and use only the read side of its selector.
func (e env) approvalTargets(dir string, args []string) (t approval.Targets, err error) {
	e.dir = dir
	e.callerDirs = nil
	e.stdinIsTerminal = func() bool { return false }
	cmd, rest, err := newRootCmd(&e, io.Discard, io.Discard).Find(args)
	if err != nil {
		return t, err
	}
	cmd.InitDefaultHelpFlag()
	if err := cmd.ParseFlags(rest); err != nil {
		return t, err
	}
	flags := cmd.Flags()
	if help, _ := flags.GetBool("help"); help {
		return t, nil
	}
	name := cmd.Name()
	if name == "prune" {
		records, err := e.loadSessions()
		if err != nil {
			return t, err
		}
		root, err := e.startRoot()
		if err != nil {
			return t, err
		}
		states, err := e.issueStates(root, records)
		if err != nil {
			return t, err
		}
		_, t.Labels = e.pruneCandidates(records, states)
		t.Details = strings.Join(t.Labels, "\n")
		return t, nil
	}
	all, _ := flags.GetBool("all")
	var kinds kindFlags
	kinds.issuesOnly, _ = flags.GetBool("issues-only")
	kinds.prsOnly, _ = flags.GetBool("prs-only")
	s := actionSelector(name, kinds)
	var sel selection
	var details strings.Builder
	if all && name == "continue" {
		sel.all = true
	} else if all {
		cands, err := s.candidates(&e)
		if err != nil {
			return t, err
		}
		sel = candidateSelection(true, cands)
	} else {
		if flags.NArg() == 0 {
			return t, errors.New("name the issues or use --all")
		}
		items, err := issuerange.ParseArgs(flags.Args(), s.labels)
		if err != nil {
			return t, err
		}
		var ok bool
		sel, _, ok = e.selectNumbers(s, items, &details, &details)
		if !ok {
			return t, errors.New(strings.TrimSpace(details.String()))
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
	if name == "continue" {
		if err := cmd.PreRunE(cmd, flags.Args()); err != nil {
			return t, err
		}
		root, err := e.startRoot()
		if err != nil {
			return t, err
		}
		var steps []step
		if sel.all {
			records, err := e.loadSessions()
			if err != nil {
				return t, err
			}
			steps, _, err = e.nextSteps(root, records)
			if err != nil {
				return t, err
			}
		} else {
			mode, _ := flags.GetString("mode")
			var ok bool
			steps, ok = e.continueSteps(sel.issues, sel.labels, mode, &details)
			if !ok {
				return t, errors.New(strings.TrimSpace(details.String()))
			}
		}
		if err := e.prepareSteps(steps); err != nil {
			return t, err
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
			if len(words) == 0 || words[0] != "merge" && !slices.Contains(session.HandOffCommands, words[0]) {
				return t, errors.New("unrecognized next step")
			}
			targets, err := e.approvalTargets(root, words)
			if err != nil {
				return t, err
			}
			line := e.stepLine(step, true)
			t.Steps = append(t.Steps, approval.Action{Dir: root, Args: words, Targets: targets, Prompt: line})
			fmt.Fprintln(&details, line)
			if targets.Details != "" {
				fmt.Fprintln(&details, targets.Details)
			}
		}
	}
	if name == "merge" {
		root, remote, err := e.endRemote()
		if err != nil {
			return t, err
		}
		numbers := sel.mergeNumbers()
		targets, err := e.fetchMergeTargets(&e, root, remote, numbers)
		if err != nil {
			return t, err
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
			return t, err
		}
		for _, n := range t.Issues {
			path := filepath.Join(root, filepath.FromSlash(draftFile(n)))
			data, err := os.ReadFile(path)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return t, err
			}
			t.Files[path] = string(data)
		}
	}
	t.Details = strings.TrimSpace(details.String())
	return t, nil
}

func (e *env) checkApproval(cmd *cobra.Command) error {
	name := cmd.Name()
	skip := cmd.Flags().Changed("skip")
	if name != "session" && !approval.Protected(name, "setup", skip) {
		return nil
	}
	// A stopped session's hand-off re-enters Cobra in the same process.
	if e.approved != nil {
		if e.samePath(e.approved.Dir, e.dir) && slices.Equal(e.approved.Args, e.runArgs) {
			return nil
		}
		return broker.ErrApproval
	}
	r, live, err := broker.Invoke(agentList(e.claude), e.dir, e.runArgs, skip)
	if err != nil {
		return err
	}
	a, mode := r.Action, r.Mode
	e.liveSession, e.liveMode, e.approved = live, mode, a
	if a == nil {
		return nil
	}
	// r.Self is the installed bot-sessions, which a branch build is not.
	if !approval.Matches(*a, r.Self, e.dir, e.runArgs, mode, e.approvalTargets) {
		return broker.ErrApproval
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
			return nil, broker.ErrApproval
		}
	}
	return b, err
}
