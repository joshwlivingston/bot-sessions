// Package approval describes each protected bot-sessions command for the
// maintainer's approval, and runs the hook that Claude Code calls before the
// run tool of the bot-sessions MCP server runs one.
package approval

import (
	"os"
	"runtime"

	"github.com/joshwlivingston/bot-sessions/internal/chatcheck"
	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/session"
)

// goos is runtime.GOOS. Tests replace it to act as Windows.
var goos = runtime.GOOS

// Targets keeps the resolved issues because a pull request can change
// which issues it closes between the prompt and the write.
type Targets struct {
	Issues  []int
	PRs     []int
	Steps   []Action
	Labels  []string
	Details string
	Files   map[string]string
	// Drafts are the plans that the command approves, which the chat must
	// show. A command that runs without a prompt leaves it empty.
	Drafts []chatcheck.Draft
	// Auto is set when the maintainer's auto files let the command run
	// without a prompt.
	Auto bool
	// AutoProblem is the error in an auto file that makes the command ask.
	AutoProblem string
}

// Resolver resolves the targets of the bot-sessions command args in dir.
type Resolver func(dir string, args []string) (Targets, error)

// Action is one protected bot-sessions command and what its prompt shows.
type Action struct {
	Dir     string
	Args    []string
	Prompt  string
	Targets Targets
	Drafts  []chatcheck.Draft
}

// Command is what a bot-sessions command declares for approval. The zero
// Command asks before the command runs.
type Command struct {
	// NoApproval lets the command run without a prompt.
	NoApproval bool
	// HandOff marks a command that a ready session hands its tab to.
	HandOff bool
}

// Commands maps each top-level bot-sessions command's name to its
// declaration. The root command's name is "". A name that the map lacks has
// the zero Command, which asks.
type Commands map[string]Command

// Protected reports whether bot-sessions name, with c's declaration, needs
// the maintainer's approval in mode. args are the arguments after the -C
// options, and skip is whether the command has --skip.
func (c Command) Protected(name string, args []string, mode string, skip bool) bool {
	if name == "" && previewsNext(args) {
		return false
	}
	// show parses its own arguments, so Cobra's help runs after approval.
	if name == ShowCommand && len(args) == 2 && (args[1] == "-h" || args[1] == "--help") {
		return false
	}
	var rest []string
	if len(args) > 0 {
		rest = args[1:]
	}
	// An auto list on a draft's issues would let a session give them
	// unprompted commands, such as merge.
	autoList := name == "draft" && hasFlag(rest, "--auto") || name == "test" && hasFlag(rest, "--draft-auto")
	// A gh read runs in the shell, as gh does.
	ghWrite := name == "gh" && gh.ParseWrite(rest, os.Getenv("GH_REPO")).IsWrite
	return !c.NoApproval || name == "review-gate" && skip || name == "draft" && mode == session.SetupMode || autoList || ghWrite
}
