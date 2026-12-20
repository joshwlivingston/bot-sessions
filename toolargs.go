package main

import (
	"fmt"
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
	flag   string
	text   string
	extra  []string
}

func addAgentFlags(cmd *cobra.Command, e *env) {
	f := cmd.Flags()
	choice := f.String("agent", "", "choose claude or codex for this workflow (default claude for new workflows)")
	if cmd.Name() != "queue" {
		f.String("claude-args", "", `pass these flags to each Claude Code session that the command opens, such as "--model opus", as one quoted argument`)
		f.String("codex-args", "", "pass flags to each Codex CLI session this command opens as one quoted argument")
	}
	cmd.PreRunE = func(*cobra.Command, []string) error {
		e.agentOptions = agentOptions{agent: *choice}
		if f.Changed("agent") {
			if err := validateAgent(*choice); err != nil {
				return err
			}
		}
		for _, name := range []string{"claude", "codex"} {
			flag := name + "-args"
			if !f.Changed(flag) {
				continue
			}
			if e.flag != "" || (e.agent != "" && name != e.agent) {
				return fmt.Errorf("--%s requires --agent %s", flag, name)
			}
			e.flag = "--" + flag
			e.text, _ = f.GetString(flag)
			var err error
			e.extra, err = splitWords(e.flag, e.text)
			if err != nil {
				return err
			}
		}
		return nil
	}
}

func (e *env) resolveAgents(records []session.Session, issues []int) error {
	e.indexAgents(records)
	for _, n := range issues {
		if err := e.checkAgent(e.selectedAgent(n)); err != nil {
			return err
		}
	}
	return nil
}

func (e *env) indexAgents(records []session.Session) {
	e.agents = make(map[int]string)
	origin := os.Getenv(worktreeEnv)
	fallback := "claude"
	for _, r := range records {
		if r.Mode == "draft" || r.Mode == session.SetupMode {
			if origin != "" && e.samePath(origin, r.Worktree) {
				fallback = agentName(r.Agent)
			}
			for _, n := range r.Step().Issues() {
				e.agents[n] = agentName(r.Agent)
			}
		}
	}
	for _, r := range records {
		if r.Known() && r.HasIssue() {
			e.agents[r.Issue] = agentName(r.Agent)
		}
	}
	e.agents[0] = fallback
}

func agentName(name string) string {
	if name == "" {
		return "claude"
	}
	return name
}

func validateAgent(name string) error {
	if name != "claude" && name != "codex" {
		return fmt.Errorf("unknown agent %q; choose claude or codex", name)
	}
	return nil
}

func (o agentOptions) checkAgent(name string) error {
	if err := validateAgent(name); err != nil {
		return err
	}
	if o.flag != "" && o.flag != "--"+name+"-args" {
		return fmt.Errorf("%s requires --agent %s", o.flag, strings.TrimSuffix(strings.TrimPrefix(o.flag, "--"), "-args"))
	}
	return nil
}

func (e *env) selectedAgent(n int) string {
	if e.agent != "" {
		return e.agent
	}
	if name := e.agents[n]; name != "" {
		return name
	}
	return agentName(e.agents[0])
}

// addRoborevArgsFlag adds --roborev-args to a command that queues a
// roborev review. The value is split before the command runs, so a bad
// value fails before the review is queued.
func addRoborevArgsFlag(cmd *cobra.Command, e *env) {
	var text string
	cmd.Flags().StringVar(&text, "roborev-args", "", `pass these flags to roborev run, such as "--agent codex --model gpt-5", as one quoted argument`)
	cmd.PreRunE = func(*cobra.Command, []string) error {
		var err error
		e.roborevArgs, err = splitWords("--roborev-args", text)
		return err
	}
}

func launches(args []string) bool {
	return len(args) > 0 && slices.Contains([]string{"plan", "build", "review", "restart", "continue"}, args[0])
}

func (e *env) withAgentArgs(args []string) []string {
	if !launches(args) {
		return args
	}
	args = slices.Clone(args)
	if e.agent != "" {
		args = append(args, "--agent", e.agent)
	}
	if e.flag != "" {
		args = append(args, e.flag, e.text)
	}
	return args
}

// Keep the recorded arguments intact for takeStoppedNext. A shared handoff
// can name issues with different agents, even when continue names only one.
func (e *env) prepareHandOff(s *step) error {
	flags := findCommand(s.args[0]).Flags()
	if err := flags.Parse(s.args[1:]); err != nil {
		return err
	}
	run := *e
	if run.agent == "" {
		run.agent, _ = flags.GetString("agent")
	}
	words := []string{s.args[0]}
	flags.Visit(func(f *pflag.Flag) {
		switch f.Name {
		case "agent":
		case "codex-args", "claude-args":
			if run.flag == "" && (run.agent == "" || f.Name == run.agent+"-args") {
				run.flag = "--" + f.Name
				run.text = f.Value.String()
			}
		default:
			words = append(words, "--"+f.Name+"="+f.Value.String())
		}
	})
	words = append(words, flags.Args()...)
	s.pending = run.withAgentArgs(words)
	var choices []string
	mixed := false
	for _, arg := range flags.Args() {
		n, err := strconv.Atoi(arg)
		if err != nil {
			continue
		}
		name := run.selectedAgent(n)
		if err := run.checkAgent(name); err != nil {
			return err
		}
		if len(choices) > 0 && name != s.agent {
			mixed = true
		}
		s.agent = name
		choices = append(choices, fmt.Sprintf("  #%d --agent %s", n, name))
	}
	if mixed {
		s.preview = e.selfCommand(quoteWords(s.pending)) + "\n" + strings.Join(choices, "\n")
	} else {
		if len(choices) == 0 {
			s.agent = run.selectedAgent(s.issue)
		}
		run.agent = s.agent
		s.preview = e.selfCommand(quoteWords(run.withAgentArgs(words)))
	}
	return nil
}
