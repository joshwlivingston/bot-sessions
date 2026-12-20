package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"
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
	agent string
	flag  string
	text  string
	extra []string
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
		if f.Changed("agent") && *choice != "claude" && *choice != "codex" {
			return fmt.Errorf("unknown agent %q; choose claude or codex", *choice)
		}
		for _, name := range []string{"claude", "codex"} {
			flag := name + "-args"
			if !f.Changed(flag) {
				continue
			}
			if name != e.selectedAgent() {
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

func (e *env) selectedAgent() string {
	if e.agent != "" {
		return e.agent
	}
	return "claude"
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

func (e *env) withAgentArgs(args []string) []string {
	if len(args) == 0 || !slices.Contains([]string{"plan", "build", "review", "restart"}, args[0]) {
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

func (e *env) stepCommand(args []string) string {
	return e.selfCommand(quoteWords(e.withAgentArgs(args)))
}
