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

// addClaudeArgsFlag adds --claude-args to a command that opens Claude Code
// sessions. The value is split before the command runs, so a bad value
// fails before any worktree or tab exists.
func addClaudeArgsFlag(cmd *cobra.Command, e *env) {
	cmd.Flags().StringVar(&e.claudeArgsText, "claude-args", "", `pass these flags to each Claude Code session that the command opens, such as "--model opus", as one quoted argument`)
	cmd.PreRunE = func(*cobra.Command, []string) error {
		var err error
		e.claudeArgs, err = splitWords("--claude-args", e.claudeArgsText)
		return err
	}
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

// withClaudeArgs adds this run's --claude-args to args, the command that a
// session's tab runs later in place of this run, so that the command opens
// its session with the same flags. A command that opens no Claude Code
// session refuses the flag, so it gets args as they are.
func (e *env) withClaudeArgs(args []string) []string {
	if e.claudeArgsText == "" || len(args) == 0 || !slices.Contains([]string{"plan", "build", "review", "restart"}, args[0]) {
		return args
	}
	return append(slices.Clone(args), "--claude-args", e.claudeArgsText)
}

// stepCommand is the command line that bot-sessions N prints for a step that runs
// args, with this run's --claude-args.
func (e *env) stepCommand(args []string) string {
	return e.selfCommand(quoteWords(e.withClaudeArgs(args)))
}
