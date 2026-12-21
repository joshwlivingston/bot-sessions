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
	queued    map[int]string

	argsSet bool
	text    string
	extra   []string
}

func addProviderFlags(cmd *cobra.Command, e *env) {
	f := cmd.Flags()
	choice := f.String("provider", "", "choose claude or codex (default claude for new workflows). Codex CLI 0.173.0 or later requires trusted session hooks and human approval. The MCP helper ships with bot-sessions. Install Codex at https://developers.openai.com/codex/cli/")
	help := `pass flags to each session this command opens as one quoted argument, such as "--model opus"`
	if cmd.Name() == "queue" {
		help = "with --refresh, " + help
	}
	f.String("provider-args", "", help)
	cmd.PreRunE = func(*cobra.Command, []string) error {
		e.providerOptions = providerOptions{provider: *choice}
		if f.Changed("provider") {
			if err := validateProvider(*choice); err != nil {
				return err
			}
		}
		e.argsSet = f.Changed("provider-args")
		if !e.argsSet {
			return nil
		}
		e.text, _ = f.GetString("provider-args")
		var err error
		e.extra, err = splitWords("--provider-args", e.text)
		return err
	}
}

func (e *env) resolveProviders(records []session.Session, issues []int) error {
	q, err := e.loadQueue()
	if err != nil {
		return err
	}
	e.queued = q.Providers
	e.indexProviders(records)
	maps.Copy(e.providers, e.queued)
	maps.Copy(e.providers, e.dequeuedProviders)
	var names []string
	for _, n := range issues {
		names = append(names, e.selectedProvider(n))
	}
	return e.requireProviders(names...)
}

func (e *env) indexProviders(records []session.Session) {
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

func (e *env) selectedProvider(n int) string {
	if e.provider != "" {
		return e.provider
	}
	if e.handOffProvider != "" && e.queued[n] == "" && e.dequeuedProviders[n] == "" {
		return e.handOffProvider
	}
	if name := e.providers[n]; name != "" {
		return name
	}
	return "claude"
}

// addReviewerArgsFlag adds --reviewer-args to a command that queues a
// roborev review. The value is split before the command runs, so a bad
// value fails before the review is queued.
func addReviewerArgsFlag(cmd *cobra.Command, e *env) {
	var text string
	reviewer := cmd.Flags().String("reviewer-provider", "", "choose claude or codex for both roborev reviews (default from roborev)")
	cmd.Flags().StringVar(&text, "reviewer-args", "", `pass these flags to roborev run, such as "--model gpt-5", as one quoted argument`)
	cmd.PreRunE = func(*cobra.Command, []string) error {
		var err error
		e.reviewerArgs, err = splitWords("--reviewer-args", text)
		if err != nil || !cmd.Flags().Changed("reviewer-provider") {
			return err
		}
		if err := validateProvider(*reviewer); err != nil {
			return err
		}
		name := *reviewer
		if name == "claude" {
			name = "claude-code"
		}
		matched := false
		for i, arg := range e.reviewerArgs {
			value, ok := strings.CutPrefix(arg, "--agent=")
			if arg == "--agent" && i+1 < len(e.reviewerArgs) {
				value = e.reviewerArgs[i+1]
			} else if !ok && arg != "--agent" {
				continue
			}
			if value != name {
				return fmt.Errorf("choose the reviewer with either --reviewer-provider or --agent in --reviewer-args")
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
	return len(args) > 0 && slices.Contains([]string{"plan", "build", "review", "restart", "continue", "draft"}, args[0])
}

func (e *env) withProviderArgs(args []string) []string {
	if !launches(args) {
		return args
	}
	args = slices.Clone(args)
	if e.provider != "" {
		args = append(args, "--provider", e.provider)
	}
	if e.text != "" {
		args = append(args, "--provider-args", e.text)
	}
	return args
}

// Keep the recorded arguments intact for takeStoppedNext. A shared handoff
// can name issues with different providers, even when continue names only one.
func (e *env) prepareHandOff(s *step) error {
	flags := findCommand(s.args[0]).Flags()
	// Older sessions saved Claude flags in the pending command.
	flags.String("claude-args", "", "")
	if err := flags.Parse(s.args[1:]); err != nil {
		return err
	}
	run := *e
	saved, _ := flags.GetString("provider")
	if flags.Changed("claude-args") {
		saved = "claude"
	}
	s.saved = saved
	run.handOffProvider = saved
	original := *e
	original.provider = saved
	words := []string{s.args[0]}
	flags.Visit(func(f *pflag.Flag) {
		switch f.Name {
		case "provider":
		case "provider-args", "claude-args":
			if !e.argsSet && (e.provider == "" || e.provider == original.selectedProvider(s.issue)) {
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
		name := run.selectedProvider(n)
		if err := validateProvider(name); err != nil {
			return err
		}
		if len(choices) > 0 && name != s.provider {
			mixed = true
		}
		s.provider = name
		s.providers = append(s.providers, name)
		line := fmt.Sprintf("  #%d --provider %s", n, name)
		if !e.argsSet && saved == name && run.text != "" {
			line += " --provider-args " + quoteWords([]string{run.text})
		}
		choices = append(choices, line)
	}
	if mixed {
		s.pending = run.withProviderArgs(words)
		if !e.argsSet && saved != "" {
			run.text = ""
		}
		s.preview = e.selfCommand(quoteWords(run.withProviderArgs(words))) + "\n" + strings.Join(choices, "\n")
	} else {
		if len(choices) == 0 {
			s.provider = run.selectedProvider(s.issue)
		}
		if !e.argsSet && saved != "" && s.provider != saved {
			run.text = ""
		}
		s.pending = run.withProviderArgs(words)
		run.provider = s.provider
		s.preview = e.selfCommand(quoteWords(run.withProviderArgs(words)))
	}
	return nil
}
