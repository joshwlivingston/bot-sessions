package approval

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/chatcheck"
	"github.com/joshwlivingston/bot-sessions/internal/words"
)

// Call is the input of the run tool of the bot-sessions MCP server.
type Call struct {
	// Dir is the absolute folder that the command runs in.
	Dir string `json:"dir"`
	// Command is the whole command line, such as
	// bot-sessions -C C:/projects/app merge 157.
	Command string `json:"command"`
	// Args are the words after bot-sessions in Command. ReadCall sets them.
	Args []string `json:"-"`
	// Approval is the hash of the action that Claude Code's permission
	// prompt showed. The approval hook sets it.
	Approval string `json:"approval,omitempty"`
}

// Target is the folder and the arguments that the call runs, after the
// -C options at the start of Args.
func (c Call) Target() (dir string, args []string) {
	dir, args = c.Dir, c.Args
	for len(args) > 1 && args[0] == "-C" {
		if filepath.IsAbs(args[1]) {
			dir = args[1]
		} else {
			dir = filepath.Join(dir, args[1])
		}
		args = args[2:]
	}
	return filepath.Clean(dir), args
}

// ShowLine is the command line that shows c's drafts: c's command with
// show after its -C options, such as bot-sessions -C C:/projects/app show
// submit 709.
func (c Call) ShowLine() string {
	i := 0
	for i+1 < len(c.Args) && c.Args[i] == "-C" {
		i += 2
	}
	words := append(append(append([]string{"bot-sessions"}, c.Args[:i]...), ShowCommand), c.Args[i:]...)
	for j, w := range words {
		words[j] = quoteWord(w)
	}
	return strings.Join(words, " ")
}

// quoteWord quotes w so that words.Split reads it back as one word.
func quoteWord(w string) string {
	switch {
	case w != "" && !strings.ContainsAny(w, " \t'\""):
		return w
	case !strings.Contains(w, "'"):
		return "'" + w + "'"
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(w) + `"`
}

// Key identifies a call by its folder and arguments.
func (c Call) Key() string {
	data, _ := json.Marshal([]any{c.Dir, c.Args})
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

// Hash identifies what the prompt for a shows.
func Hash(a Action) string {
	data, _ := json.Marshal(a)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

// ReadCall reads the run tool's input. Codex's hook passes it as an object
// or as its JSON text.
func ReadCall(raw json.RawMessage) (Call, error) {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		raw = json.RawMessage(text)
	}
	var c Call
	if err := json.Unmarshal(raw, &c); err != nil || !filepath.IsAbs(c.Dir) {
		return c, errors.New(callUsage)
	}
	fields, err := words.Split("command", c.Command)
	if err != nil {
		return c, fmt.Errorf("%v. %s", err, callUsage)
	}
	if len(fields) < 2 || fields[0] != "bot-sessions" {
		return c, errors.New(callUsage)
	}
	c.Args = fields[1:]
	return c, nil
}

const callUsage = "the run tool needs dir, the absolute folder that the command runs in, and command, the command line that starts with bot-sessions, such as bot-sessions -C C:/projects/app merge 157"

// Unreadable returns the denial for an action whose title, body or file the
// prompt can't show, or "".
func Unreadable(a Action) string {
	for _, draft := range a.Drafts {
		for _, texts := range [][]chatcheck.Text{draft.Titles, draft.Bodies} {
			for _, t := range texts {
				if !t.Known {
					return chatcheck.DenyUnknown
				}
			}
		}
	}
	name := CommandName(a.Args)
	if name == "submit" && len(a.Targets.Issues) != len(a.Drafts) || name == "draft" && a.Targets.Files != nil && len(a.Targets.Files) == 0 {
		return chatcheck.DenyUnknown
	}
	return ""
}

// DescribeCall describes the run tool's call c in mode, and refuses an
// action whose title, body or file the prompt can't show.
func DescribeCall(c Call, mode string, commands Commands, resolve Resolver) (Action, error) {
	dir, args := c.Target()
	a, err := Describe(dir, args, mode, commands, resolve)
	if err != nil {
		return a, err
	}
	if text := Unreadable(a); text != "" {
		return a, errors.New(text)
	}
	return a, nil
}

// DeniesUnshown reports whether the run tool denies a while the current
// turn's chat lacks a title or body that a sends, in place of a warning in
// the prompt. The agent never sees the warning, and a command that runs
// automatically has no prompt to show it.
func DeniesUnshown(a Action) bool {
	return CommandName(a.Args) == "issue" || a.Targets.Auto
}
