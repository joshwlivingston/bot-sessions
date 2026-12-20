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

type providerOptions struct {
	provider  string
	providers map[int]string
	flag      string
	text      string
	extra     []string
}

func addProviderFlags(cmd *cobra.Command, e *env) {
	f := cmd.Flags()
	choice := f.String("provider", "", "choose claude or codex for this workflow (default claude for new workflows)")
	if cmd.Name() != "queue" {
		f.String("claude-args", "", `pass these flags to each Claude Code session that the command opens, such as "--model opus", as one quoted argument`)
		f.String("codex-args", "", "pass flags to each Codex CLI session this command opens as one quoted argument")
	}
	cmd.PreRunE = func(*cobra.Command, []string) error {
		e.providerOptions = providerOptions{provider: *choice}
		if f.Changed("provider") {
			if err := validateProvider(*choice); err != nil {
				return err
			}
		}
		for _, name := range []string{"claude", "codex"} {
			flag := name + "-args"
			if !f.Changed(flag) {
				continue
			}
			if e.flag != "" || (e.provider != "" && name != e.provider) {
				return fmt.Errorf("--%s requires --provider %s", flag, name)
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

func (e *env) resolveProviders(records []session.Session, issues []int) error {
	var queued map[int]string
	if e.provider == "" {
		q, err := e.loadQueue()
		if err != nil {
			return err
		}
		queued = q.Providers
	}
	e.indexProviders(records, queued)
	maps.Copy(e.providers, e.dequeuedProviders)
	for _, n := range issues {
		if err := e.checkProvider(e.selectedProvider(n)); err != nil {
			return err
		}
	}
	return nil
}

func (e *env) indexProviders(records []session.Session, queued map[int]string) {
	e.providers = make(map[int]string)
	origin := os.Getenv(worktreeEnv)
	fallback := "claude"
	for _, r := range records {
		if r.Mode == "draft" || r.Mode == session.SetupMode {
			if origin != "" && e.samePath(origin, r.Worktree) {
				fallback = providerName(r.Provider)
			}
			for _, n := range r.Step().Issues() {
				e.providers[n] = providerName(r.Provider)
			}
		}
	}
	// A manual launch may already have replaced the queued choice.
	maps.Copy(e.providers, queued)
	for _, r := range records {
		if r.Known() && r.HasIssue() {
			e.providers[r.Issue] = providerName(r.Provider)
		}
	}
	e.providers[0] = fallback
}

func providerName(name string) string {
	if name == "" {
		return "claude"
	}
	return name
}

func validateProvider(name string) error {
	if name != "claude" && name != "codex" {
		return fmt.Errorf("unknown provider %q; choose claude or codex", name)
	}
	return nil
}

func (o providerOptions) checkProvider(name string) error {
	if err := validateProvider(name); err != nil {
		return err
	}
	if o.flag != "" && o.flag != "--"+name+"-args" {
		return fmt.Errorf("%s requires --provider %s", o.flag, strings.TrimSuffix(strings.TrimPrefix(o.flag, "--"), "-args"))
	}
	return nil
}

func (e *env) selectedProvider(n int) string {
	if e.provider != "" {
		return e.provider
	}
	if name := e.providers[n]; name != "" {
		return name
	}
	return providerName(e.providers[0])
}

// addRoborevArgsFlag adds --roborev-args to a command that queues a
// roborev review. The value is split before the command runs, so a bad
// value fails before the review is queued.
func addRoborevArgsFlag(cmd *cobra.Command, e *env) {
	var text string
	reviewer := cmd.Flags().String("reviewer-provider", "", "choose claude or codex for both roborev reviews (default from roborev)")
	cmd.Flags().StringVar(&text, "roborev-args", "", `pass these flags to roborev run, such as "--model gpt-5", as one quoted argument`)
	cmd.PreRunE = func(*cobra.Command, []string) error {
		var err error
		e.roborevArgs, err = splitWords("--roborev-args", text)
		if err != nil || !cmd.Flags().Changed("reviewer-provider") {
			return err
		}
		if err := validateProvider(*reviewer); err != nil {
			return err
		}
		for _, arg := range e.roborevArgs {
			if arg == "--agent" || strings.HasPrefix(arg, "--agent=") {
				return fmt.Errorf("choose the reviewer with either --reviewer-provider or --agent in --roborev-args")
			}
		}
		name := *reviewer
		if name == "claude" {
			name = "claude-code"
		}
		e.roborevArgs = append([]string{"--agent", name}, e.roborevArgs...)
		return nil
	}
}

func launches(args []string) bool {
	return len(args) > 0 && slices.Contains([]string{"plan", "build", "review", "restart", "continue"}, args[0])
}

func (e *env) withProviderArgs(args []string) []string {
	if !launches(args) {
		return args
	}
	args = slices.Clone(args)
	if e.provider != "" {
		args = append(args, "--provider", e.provider)
	}
	if e.flag != "" {
		args = append(args, e.flag, e.text)
	}
	return args
}

// Keep the recorded arguments intact for takeStoppedNext. A shared handoff
// can name issues with different providers, even when continue names only one.
func (e *env) prepareHandOff(s *step) error {
	flags := findCommand(s.args[0]).Flags()
	if err := flags.Parse(s.args[1:]); err != nil {
		return err
	}
	run := *e
	if run.provider == "" {
		run.provider, _ = flags.GetString("provider")
	}
	words := []string{s.args[0]}
	flags.Visit(func(f *pflag.Flag) {
		switch f.Name {
		case "provider":
		case "codex-args", "claude-args":
			if run.flag == "" && (run.provider == "" || f.Name == run.provider+"-args") {
				run.flag = "--" + f.Name
				run.text = f.Value.String()
			}
		default:
			words = append(words, "--"+f.Name+"="+f.Value.String())
		}
	})
	words = append(words, flags.Args()...)
	s.pending = run.withProviderArgs(words)
	var choices []string
	mixed := false
	for _, arg := range flags.Args() {
		n, err := strconv.Atoi(arg)
		if err != nil {
			continue
		}
		name := run.selectedProvider(n)
		if err := run.checkProvider(name); err != nil {
			return err
		}
		if len(choices) > 0 && name != s.provider {
			mixed = true
		}
		s.provider = name
		choices = append(choices, fmt.Sprintf("  #%d --provider %s", n, name))
	}
	if mixed {
		s.preview = e.selfCommand(quoteWords(s.pending)) + "\n" + strings.Join(choices, "\n")
	} else {
		if len(choices) == 0 {
			s.provider = run.selectedProvider(s.issue)
		}
		run.provider = s.provider
		s.preview = e.selfCommand(quoteWords(run.withProviderArgs(words)))
	}
	return nil
}
