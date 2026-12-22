package main

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/session"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// splitWords splits a flag's value into words, as a shell would. Spaces and
// tabs separate words. Single quotes keep their text as written. Double
// quotes group words, and inside them \" and \\ are escapes. A backslash
// anywhere else stays as written, so a Windows path such as C:\work keeps
// its backslashes. flag names the flag in the error for an unclosed quote.
func splitWords(flag, value string) ([]string, error) {
	var words []string
	var word strings.Builder
	// inWord is true once the word has begun, so that '' and "" add an
	// empty word.
	inWord := false
	for i := 0; i < len(value); i++ {
		switch c := value[i]; c {
		case ' ', '\t':
			if inWord {
				words = append(words, word.String())
				word.Reset()
				inWord = false
			}
		case '\'':
			end := strings.IndexByte(value[i+1:], '\'')
			if end < 0 {
				return nil, fmt.Errorf("%s has an unclosed ' quote", flag)
			}
			word.WriteString(value[i+1 : i+1+end])
			i += end + 1
			inWord = true
		case '"':
			closed := false
			for i++; i < len(value); i++ {
				c := value[i]
				if c == '"' {
					closed = true
					break
				}
				if c == '\\' && i+1 < len(value) && (value[i+1] == '"' || value[i+1] == '\\') {
					i++
					c = value[i]
				}
				word.WriteByte(c)
			}
			if !closed {
				return nil, fmt.Errorf("%s has an unclosed \" quote", flag)
			}
			inWord = true
		default:
			word.WriteByte(c)
			inWord = true
		}
	}
	if inWord {
		words = append(words, word.String())
	}
	return words, nil
}

type agentOptions struct {
	agent  string
	agents map[int]string
	queued map[int]string

	argsSet bool
	text    string
	extra   []string
}

func addAgentFlags(cmd *cobra.Command, e *env) {
	f := cmd.Flags()
	choice := f.String("agent", "", "choose claude or codex (default claude for new workflows). Codex CLI 0.176.0 or later requires trusted session hooks and human approval. The MCP helper ships with bot-sessions. Install Codex at https://developers.openai.com/codex/cli/")
	help := `pass flags to each session this command opens as one quoted argument, such as "--model opus"`
	if cmd.Name() == "queue" {
		help = "with --refresh, " + help
	}
	f.String("agent-args", "", help)
	cmd.PreRunE = func(*cobra.Command, []string) error {
		e.agentOptions = agentOptions{agent: *choice}
		if f.Changed("agent") {
			if err := validateAgent(*choice); err != nil {
				return err
			}
		}
		e.argsSet = f.Changed("agent-args")
		if !e.argsSet {
			return nil
		}
		e.text, _ = f.GetString("agent-args")
		var err error
		e.extra, err = splitWords("--agent-args", e.text)
		return err
	}
}

func (e *env) resolveAgents(records []session.Session, issues []int) error {
	q, err := e.loadQueue()
	if err != nil {
		return err
	}
	e.queued = q.Agents
	e.indexAgents(records)
	maps.Copy(e.agents, e.queued)
	maps.Copy(e.agents, e.dequeuedAgents)
	var names []string
	for _, n := range issues {
		names = append(names, e.selectedAgent(n))
	}
	return e.requireAgents(names...)
}

func (e *env) indexAgents(records []session.Session) {
	e.agents = make(map[int]string)
	origin := os.Getenv(worktreeEnv)
	fallback := defaultAgent
	for _, r := range records {
		if r.Mode == "draft" || r.Mode == session.SetupMode {
			if origin != "" && e.samePath(origin, r.Worktree) {
				fallback = recordedAgent(r.Agent)
			}
			for _, n := range r.Step().Issues() {
				e.agents[n] = recordedAgent(r.Agent)
			}
		}
	}
	for _, r := range records {
		if r.Known() && r.HasIssue() {
			e.agents[r.Issue] = recordedAgent(r.Agent)
		}
	}
	e.agents[0] = fallback
}

func (e *env) selectedAgent(n int) string {
	if e.agent != "" {
		return e.agent
	}
	if e.handOffAgent != "" && e.queued[n] == "" && e.dequeuedAgents[n] == "" {
		return e.handOffAgent
	}
	if name := e.agents[n]; name != "" {
		return name
	}
	return defaultAgent
}

// addReviewerArgsFlag adds --reviewer-args to a command that queues a
// roborev review. The value is split before the command runs, so a bad
// value fails before the review is queued.
func addReviewerArgsFlag(cmd *cobra.Command, e *env) {
	var text string
	reviewer := cmd.Flags().String("reviewer-agent", "", "choose claude or codex for both roborev reviews (default from roborev)")
	cmd.Flags().StringVar(&text, "reviewer-args", "", `pass these flags to roborev run, such as "--model gpt-5", as one quoted argument`)
	cmd.PreRunE = func(*cobra.Command, []string) error {
		var err error
		e.reviewerArgs, err = splitWords("--reviewer-args", text)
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
	return len(args) > 0 && (stepPrefix(args) == "bot-sessions" || slices.Contains([]string{"plan", "build", "review", "restart", "draft"}, args[0]))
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
	return args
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
			if !e.argsSet && (e.agent == "" || e.agent == original.selectedAgent(s.issue)) {
				run.text = f.Value.String()
			}
		default:
			words = append(words, "--"+f.Name+"="+f.Value.String())
		}
	})
	words = append(words, flags.Args()...)
	var choices []string
	mixed := false
	for _, arg := range flags.Args() {
		n, err := strconv.Atoi(arg)
		if err != nil {
			continue
		}
		name := run.selectedAgent(n)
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
	if mixed {
		s.pending = run.withAgentArgs(words)
		if !e.argsSet && saved != "" {
			run.text = ""
		}
		s.preview = e.selfCommand(quoteWords(run.withAgentArgs(words))) + "\n" + strings.Join(choices, "\n")
	} else {
		if len(choices) == 0 {
			s.agent = run.selectedAgent(s.issue)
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
