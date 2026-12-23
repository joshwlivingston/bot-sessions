package main

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/claude"
	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/joshwlivingston/bot-sessions/internal/words"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

type agentOptions struct {
	agent string
	// last holds each issue's last recorded agent, model and effort.
	last   map[int]choice
	queued map[int]string
	// keepAgent is set by the hidden --keep-agent flag, which a hand-off
	// that an automatic run recorded carries.
	keepAgent bool
	// autoRun is set when the maintainer's auto files let this run go
	// without a prompt.
	autoRun bool

	argsSet bool
	text    string
	extra   []string
}

// keepAgentCommands lists the commands with --keep-agent: each one that
// opens issue sessions. bot-sessions N's root command has it too.
var keepAgentCommands = []string{"plan", "build", "review", "restart", "replan"}

func addAgentFlags(cmd *cobra.Command, e *env) {
	addPrefixedAgentFlags(cmd, e, "")
}

// addPrefixedAgentFlags adds the agent flags with prefix before each name,
// such as --draft-agent for prefix "draft-".
func addPrefixedAgentFlags(cmd *cobra.Command, e *env, prefix string) {
	f := cmd.Flags()
	agentFlag, argsFlag := prefix+"agent", prefix+"agent-args"
	choice := f.String(agentFlag, "", "choose claude or codex. Without it, the step's default from bot-sessions defaults applies. Codex CLI 0.176.0 or later requires trusted session hooks and human approval. Every Codex session except setup runs in Codex's background server with remote control on, and \"codex remote-control pair\" pairs a phone once. The MCP helper ships with bot-sessions. Install Codex at https://developers.openai.com/codex/cli/")
	help := `pass flags to each session this command opens as one quoted argument, such as "--model opus", in place of the step's default model and effort`
	if cmd.Name() == "queue" {
		help = "with --refresh, " + help
	}
	f.String(argsFlag, "", help)
	var keep *bool
	if prefix == "" && (cmd.Name() == "bot-sessions" || slices.Contains(keepAgentCommands, cmd.Name())) {
		keep = f.Bool("keep-agent", false, "keep each issue's last agent, model and effort, as an automatic run does")
		_ = f.MarkHidden("keep-agent")
	}
	cmd.PreRunE = func(*cobra.Command, []string) error {
		e.agentOptions = agentOptions{agent: *choice, autoRun: e.autoRun}
		if keep != nil {
			e.keepAgent = *keep
		}
		if f.Changed(agentFlag) {
			if err := validateAgent(*choice); err != nil {
				return err
			}
		}
		e.argsSet = f.Changed(argsFlag)
		if !e.argsSet {
			return nil
		}
		e.text, _ = f.GetString(argsFlag)
		var err error
		e.extra, err = words.Split("--"+argsFlag, e.text)
		return err
	}
}

// resolveAgents loads the queue and the issues' last choices, and checks
// that the agent of each issue's session in mode is installed. With an
// empty mode, each issue's recorded mode applies.
func (e *env) resolveAgents(records []session.Session, issues []int, mode string) error {
	q, err := e.loadQueue()
	if err != nil {
		return err
	}
	e.queued = q.Agents
	e.indexAgents(records)
	var names []string
	for _, n := range issues {
		m := mode
		if m == "" {
			if i := slices.IndexFunc(records, func(r session.Session) bool { return r.Issue == n && r.Known() && r.HasIssue() }); i >= 0 {
				m = records[i].Mode
			}
		}
		c, _, err := e.sessionChoice(n, m)
		if err != nil {
			return err
		}
		names = append(names, c.Agent)
	}
	return e.requireAgents(names...)
}

// indexAgents records each issue's last agent, model and effort: its own
// latest session's, or else the draft session's that filed it.
func (e *env) indexAgents(records []session.Session) {
	e.last = make(map[int]choice)
	for _, r := range records {
		if r.Mode == "draft" || r.Mode == session.SetupMode {
			for _, n := range r.Step().Issues() {
				e.last[n] = recordedChoice(r)
			}
		}
	}
	for _, r := range records {
		if r.Known() && r.HasIssue() {
			e.last[r.Issue] = recordedChoice(r)
		}
	}
}

func recordedChoice(r session.Session) choice {
	return choice{Agent: recordedAgent(r.Agent), Model: r.Model, Effort: r.Effort}
}

// automatic reports whether this run keeps each issue's last choice: the
// auto files let it run without a prompt, or an automatic run recorded it
// as a hand-off.
func (e *env) automatic() bool {
	return e.autoRun || e.keepAgent
}

// keepsLast reports whether issue n's session keeps the issue's last
// choice: the run is automatic, and the issue has a recorded choice.
func (e *env) keepsLast(n int) bool {
	_, ok := e.last[n]
	return ok && n > 0 && e.automatic()
}

// sessionChoice returns the agent, model and effort of issue n's session in
// mode, and whether a command's flags chose it. The order is --agent, a
// hand-off's saved --agent, a queued agent, then for an automatic run the
// issue's last choice, then the step's default. n is 0 for a step without
// an issue.
func (e *env) sessionChoice(n int, mode string) (choice, bool, error) {
	if e.agent != "" {
		return choice{Agent: e.agent}, true, nil
	}
	if e.handOffAgent != "" && e.queued[n] == "" && e.dequeuedAgents[n] == "" {
		return choice{Agent: e.handOffAgent}, true, nil
	}
	if name := e.dequeuedAgents[n]; name != "" {
		return choice{Agent: name}, true, nil
	}
	if name := e.queued[n]; name != "" {
		return choice{Agent: name}, true, nil
	}
	if e.keepsLast(n) {
		return e.last[n], false, nil
	}
	if !slices.Contains(defaultNames, mode) {
		return choice{Agent: defaultAgent}, false, nil
	}
	// Outside a repository, such as for bot-sessions setup in a new
	// folder, only the account's file applies.
	root, err := e.startRoot()
	if err != nil {
		root = ""
	}
	c, err := e.stepDefault(root, mode)
	return c, false, err
}

// requireDefaultAgent checks that the agent of a session in mode, which
// lacks an issue, is installed.
func (e *env) requireDefaultAgent(mode string) error {
	c, _, err := e.sessionChoice(0, mode)
	if err != nil {
		return err
	}
	return e.requireAgents(c.Agent)
}

// selectedAgent is the agent of sessionChoice, or the default agent when
// the defaults files hold an error, which the session's start reports.
func (e *env) selectedAgent(n int, mode string) string {
	c, _, err := e.sessionChoice(n, mode)
	if err != nil {
		return defaultAgent
	}
	return c.Agent
}

// modelArgs returns the agent flags for a session with choice c: the
// command's --agent-args when it has them, and otherwise the flags for c's
// model and effort. used is false when c's model and effort stay unused.
func (e *env) modelArgs(c choice) (extra []string, used bool) {
	extra = e.extra
	argsSet := e.argsSet
	if e.handOffArgsOnly && c.Agent != e.handOffAgent {
		extra, argsSet = nil, false
	}
	if argsSet {
		return extra, false
	}
	a := agentOrDefault(agentList(claude.Claude{}), c.Agent)
	return a.ModelArgs(c.Model, c.Effort), true
}

// addReviewerArgsFlag adds --reviewer-args to a command that queues a
// roborev review. The value is split before the command runs, so a bad
// value fails before the review is queued.
func addReviewerArgsFlag(cmd *cobra.Command, e *env) {
	var text string
	reviewer := cmd.Flags().String("reviewer-agent", "", "choose claude or codex for both roborev reviews, in place of the diff-review and pr-review defaults from bot-sessions defaults")
	cmd.Flags().StringVar(&text, "reviewer-args", "", `pass these flags to roborev run, such as "--model gpt-5", as one quoted argument`)
	cmd.PreRunE = func(*cobra.Command, []string) error {
		var err error
		e.reviewerSet = cmd.Flags().Changed("reviewer-agent") || cmd.Flags().Changed("reviewer-args")
		e.reviewerArgs, err = words.Split("--reviewer-args", text)
		if err != nil || !cmd.Flags().Changed("reviewer-agent") {
			return err
		}
		if err := validateAgent(*reviewer); err != nil {
			return err
		}
		name := roborevAgent(*reviewer)
		matched := false
		for i, arg := range e.reviewerArgs {
			value, ok := strings.CutPrefix(arg, "--agent=")
			if arg == "--agent" && i+1 < len(e.reviewerArgs) {
				value = e.reviewerArgs[i+1]
			} else if !ok && arg != "--agent" {
				continue
			}
			if value != name {
				return fmt.Errorf("choose the reviewer with either --reviewer-agent or --agent in --reviewer-args")
			}
			matched = true
		}
		if matched {
			return nil
		}
		e.reviewerArgs = append([]string{"--agent", name}, e.reviewerArgs...)
		return nil
	}
}

func launches(args []string) bool {
	return len(args) > 0 && (stepPrefix(args) == "bot-sessions" || slices.Contains([]string{"plan", "build", "review", "restart", "replan", "draft"}, args[0]))
}

func (e *env) withAgentArgs(args []string) []string {
	if !launches(args) {
		return args
	}
	args = slices.Clone(args)
	if e.agent != "" {
		args = append(args, "--agent", e.agent)
	}
	if e.text != "" {
		args = append(args, "--agent-args", e.text)
	}
	if e.keepAgent && !slices.ContainsFunc(args, isKeepAgent) && (stepPrefix(args) == "bot-sessions" || slices.Contains(keepAgentCommands, args[0])) {
		args = append(args, "--keep-agent")
	}
	return args
}

func isKeepAgent(arg string) bool {
	return arg == "--keep-agent" || strings.HasPrefix(arg, "--keep-agent=")
}

// withKeepAgent adds --keep-agent to args, a command that a hand-off runs
// later outside an approval, when this run is automatic.
func (e *env) withKeepAgent(args []string) []string {
	if !e.automatic() || len(args) == 0 || slices.ContainsFunc(args, isKeepAgent) {
		return args
	}
	if stepPrefix(args) != "bot-sessions" && !slices.Contains(keepAgentCommands, args[0]) {
		return args
	}
	return append(slices.Clone(args), "--keep-agent")
}

// Keep the recorded arguments intact for takeStoppedNext. A shared handoff
// can name issues with different agents, even when bot-sessions N names
// only one.
func (e *env) prepareHandOff(s *step) error {
	name := strings.TrimPrefix(strings.TrimPrefix(stepPrefix(s.args), "bot-sessions"), " ")
	flags := findCommand(name).Flags()
	// Older sessions saved Claude flags in the pending command.
	if flags.Lookup("claude-args") == nil {
		flags.String("claude-args", "", "")
	}
	if err := flags.Parse(stepWords(s.args)); err != nil {
		return err
	}
	run := *e
	if keep, _ := flags.GetBool("keep-agent"); keep {
		run.keepAgent = true
	}
	saved, _ := flags.GetString("agent")
	if flags.Changed("claude-args") {
		saved = defaultAgent
	}
	s.saved = saved
	run.handOffAgent = saved
	original := *e
	original.agent = saved
	var words []string
	if name != "" {
		words = append(words, name)
	}
	flags.Visit(func(f *pflag.Flag) {
		switch f.Name {
		case "agent":
		case "agent-args", "claude-args":
			if !e.argsSet && (e.agent == "" || e.agent == original.selectedAgent(s.issue, s.mode)) {
				run.text = f.Value.String()
			}
		default:
			words = append(words, "--"+f.Name+"="+f.Value.String())
		}
	})
	words = append(words, flags.Args()...)
	var choices []string
	// A hand-off to bot-sessions N leaves each issue's step, and so its
	// default, to the nested run, which checks and opens its agent.
	mixed, unknown := false, false
	for _, arg := range flags.Args() {
		n, err := strconv.Atoi(arg)
		if err != nil {
			continue
		}
		c, flagged, err := run.sessionChoice(n, s.mode)
		if err != nil {
			return err
		}
		if s.mode == "" && !flagged && !run.keepsLast(n) {
			unknown = true
			continue
		}
		name := c.Agent
		if err := validateAgent(name); err != nil {
			return err
		}
		if len(choices) > 0 && name != s.agent {
			mixed = true
		}
		s.agent = name
		s.agents = append(s.agents, name)
		line := fmt.Sprintf("  #%d --agent %s", n, name)
		if !e.argsSet && saved == name && run.text != "" {
			line += " --agent-args " + quoteWords([]string{run.text})
		}
		choices = append(choices, line)
	}
	if unknown {
		mixed, choices, s.agents, s.agent = false, nil, nil, ""
	}
	if mixed {
		s.pending = run.withAgentArgs(words)
		if !e.argsSet && saved != "" {
			run.text = ""
		}
		s.preview = e.selfCommand(quoteWords(run.withAgentArgs(words))) + "\n" + strings.Join(choices, "\n")
	} else {
		if len(choices) == 0 && !unknown {
			c, _, err := run.sessionChoice(s.issue, s.mode)
			if err != nil {
				return err
			}
			s.agent = c.Agent
		}
		if !e.argsSet && saved != "" && s.agent != saved {
			run.text = ""
		}
		s.pending = run.withAgentArgs(words)
		run.agent = s.agent
		s.preview = e.selfCommand(quoteWords(run.withAgentArgs(words)))
	}
	return nil
}
