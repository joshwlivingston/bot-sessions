package approval

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/chatcheck"
	"github.com/joshwlivingston/bot-sessions/internal/git"
)

// ShowCommand is the command that shows another command's drafts.
const ShowCommand = "show"

// MaxShown is the longest ShowText, in characters, whose drafts
// bot-sessions show marks as shown. Claude Code cuts a hook's message at
// 10,000 characters, so the maintainer would see only part of longer text.
const MaxShown = 10000

// ShowDrafts describes the bot-sessions command args in dir, and returns
// each draft whose title and body the command sends, or whose plan it
// approves. It returns an error when the command sends no title, body or
// plan, or when it sends a title or body that bot-sessions can't read.
func ShowDrafts(dir string, args []string, mode string, commands Commands, resolve Resolver) ([]chatcheck.Draft, error) {
	name := CommandName(args)
	switch {
	case len(args) == 0:
		return nil, errors.New("name the command whose draft bot-sessions show shows, such as bot-sessions show submit 12")
	case name == ShowCommand:
		return nil, errors.New("bot-sessions show shows another command's draft, and show sends none")
	}
	a, err := describe(dir, args, mode, commands, resolve)
	if err != nil {
		return nil, err
	}
	command := "bot-sessions " + strings.Join(args, " ")
	var drafts []chatcheck.Draft
	for _, d := range a.Drafts {
		if len(d.Titles)+len(d.Bodies)+len(d.Plans) == 0 {
			continue
		}
		for _, texts := range [][]chatcheck.Text{d.Titles, d.Bodies} {
			for _, t := range texts {
				switch {
				case !t.Known && t.Source != "":
					return nil, fmt.Errorf("%s sends a title or body that %s", command, t.Source)
				case !t.Known:
					return nil, fmt.Errorf("%s sends a title or body that bot-sessions can't read", command)
				}
			}
		}
		drafts = append(drafts, d)
	}
	if len(drafts) == 0 {
		// A plan that render-plan must render again is left out of the drafts,
		// and only a Problem line names it.
		var problems []string
		for _, line := range strings.Split(a.Targets.Details, "\n") {
			if p, ok := strings.CutPrefix(line, "Problem: "); ok {
				problems = append(problems, p)
			}
		}
		if len(problems) > 0 {
			return nil, fmt.Errorf("%s approves a plan that bot-sessions show can't show: %s", command, strings.Join(problems, "; "))
		}
		return nil, fmt.Errorf("%s sends no title, body or plan, so bot-sessions show has nothing to show", command)
	}
	return drafts, nil
}

// showAction describes bot-sessions show: its prompt is the markdown of
// each draft that the shown command sends. Showing a draft changes nothing,
// so the call runs without a prompt and leaves Drafts empty.
func showAction(dir string, args []string, mode string, commands Commands, resolve Resolver) (Action, error) {
	drafts, err := ShowDrafts(dir, args[1:], mode, commands, resolve)
	if err != nil {
		return Action{}, err
	}
	return Action{Dir: dir, Args: args, Prompt: ShowText(drafts), Targets: Targets{Auto: true}}, nil
}

// ShowText is the markdown of each of drafts, which the hook's message and
// bot-sessions show both print.
func ShowText(drafts []chatcheck.Draft) string {
	var texts []string
	for _, d := range drafts {
		texts = append(texts, chatcheck.Markdown(d))
	}
	return strings.Join(texts, "\n")
}

// ShowMessage is the text that the agent's UI shows in the maintainer's
// chat for a, or "" when a doesn't run bot-sessions show.
func ShowMessage(a Action) string {
	if CommandName(a.Args) != ShowCommand {
		return ""
	}
	return a.Prompt
}

// shownDir is the folder that records the drafts that bot-sessions show
// showed in dir's repository: shown in the bot-sessions folder of the Git
// common directory, which every worktree shares.
func shownDir(dir string) (string, error) {
	common, err := (git.Git{}).CommonDir(dir)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.FromSlash(common), "bot-sessions", "shown"), nil
}

// RecordShown records d as shown in dir's repository, as an empty file
// named by its hash.
func RecordShown(dir string, d chatcheck.Draft) error {
	shown, err := shownDir(dir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(shown, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(shown, chatcheck.DraftHash(d)), nil, 0o644)
}

// ShownDraft reports whether bot-sessions show showed a draft in dir's
// repository, with the same title, body and details.
func ShownDraft(dir string) func(chatcheck.Draft) bool {
	return func(d chatcheck.Draft) bool {
		shown, err := shownDir(dir)
		if err != nil {
			return false
		}
		_, err = os.Stat(filepath.Join(shown, chatcheck.DraftHash(d)))
		return err == nil
	}
}
