// Package chatcheck checks that the chat in the current turn showed the
// title and body that a bot-sessions command sends, before the permission
// prompt asks for it.
package chatcheck

import (
	"slices"
	"strings"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
)

// NoChatWarning starts the prompt when the hook can't read the transcript.
const NoChatWarning = "Warning: bot-sessions can't read the session's chat, so it didn't check that the draft was shown"

// UnshownWarning starts the prompt when the chat in the current turn lacks a
// write's title or body that the hook can read. The permission prompt can cut
// off a long body, so the chat is where the maintainer usually reads it.
const UnshownWarning = "Warning: the chat in this turn lacks this write's exact title or body. Read the full text in this prompt before you approve."

// DenyUnshown starts the hook's denial the first time in a turn that the
// chat lacks a command's title or body. The agent never sees a warning in the
// permission prompt, but it sees a denial.
const DenyUnshown = "bot-sessions approval blocked this write, because the chat in this turn lacks its exact title or body. Show the draft in chat, with the body in a fenced code block, then run the same command again."

// DenyUnknown is the hook's message when a write's title or body is one that
// the hook can't read, so neither the chat nor the prompt can show it.
const DenyUnknown = "bot-sessions approval blocked this write, because it can't read the write's title or body, and the permission prompt must show the full text. A Missing entry with a which clause names text that bot-sessions can't read."

// DenyUnread follows DenyUnknown when the hook can't read a title or body, so
// no chat can show it.
const DenyUnread = "bot-sessions approval can't read a title or body that the shell expands, that comes from standard input, or that comes from a file it can't read. Pass each one as quoted text, or write the body to a file first: in Bash with a quoted here-document, or in PowerShell with an @'...'@ here-string piped to Set-Content."

// Check reads the current turn's chat from the transcript at path and
// compares it with drafts. It returns the text that starts the permission
// prompt, or "" when the chat shows every draft. deny is true when a title
// or body can't be read, and text is then the whole denial.
//
// When command is set and the chat lacks a draft, Check denies the first
// time in the turn. A Claude Code transcript can lag behind the chat, so
// once the turn holds that denial for the same command, Check warns instead.
// An empty command always warns.
func Check(path string, drafts []Draft, command string, read func(path string) (agent.Turn, error)) (text string, deny bool) {
	if len(drafts) == 0 {
		return "", false
	}
	if path == "" {
		return NoChatWarning, false
	}
	missing, unread, unknown, results, err := chatMissing(path, drafts, Wait, read)
	switch {
	case err != nil:
		return NoChatWarning, false
	case unknown:
		msg := DenyUnknown
		if unread {
			msg += " " + DenyUnread
		}
		return msg + "\n\n" + missing, true
	case missing != "" && command != "" && !deniedBefore(results, command):
		return DenyUnshown + "\n\n" + missing, true
	case missing != "":
		return UnshownWarning + "\n\n" + missing, false
	}
	return "", false
}

// deniedBefore reports whether an earlier result for command holds the
// DenyUnshown denial.
func deniedBefore(results []agent.ToolResult, command string) bool {
	return slices.ContainsFunc(results, func(r agent.ToolResult) bool {
		return r.Command == command && strings.Contains(r.Text, DenyUnshown)
	})
}

// Wait is how long Check waits for the transcript to show a draft.
// Claude Code can write a text block that the chat showed to the transcript
// seconds after the next tool's hook starts.
var Wait = 5 * time.Second

// chatMissing reads the current turn's chat from the transcript at path and
// describes each draft it lacks, as unshown does. While a draft that the hook
// can read is missing, it reads the transcript again every 100 ms until wait
// has passed. results holds the turn's results for tool uses that have a
// command.
func chatMissing(path string, drafts []Draft, wait time.Duration, read func(path string) (agent.Turn, error)) (missing string, unread, unknown bool, results []agent.ToolResult, err error) {
	deadline := time.Now().Add(wait)
	for {
		turn, err := read(path)
		if err != nil {
			return "", false, false, nil, err
		}
		missing, unread, unknown = unshown(drafts, turn.Texts)
		if missing == "" || unknown || !time.Now().Before(deadline) {
			return missing, unread, unknown, turn.Results, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// Draft is the text that one bot-sessions command sends to GitHub, which
// the chat must show before the write runs.
type Draft struct {
	Action, Repo string
	Titles       []Text
	Bodies       []Text
}

// Text is one title or body of a Draft.
type Text struct {
	Text string
	// Known is false when the hook can't read the text, such as a variable,
	// unknown standard input or a missing file.
	Known bool
	// Source names where an unknown text comes from when the shell isn't the
	// cause, such as a draft that the hook can't find.
	Source string
}

// unshown describes each draft whose title or body chat's messages lack, or
// returns "" when they show them all. A title counts anywhere in a message. A
// body counts only inside one fenced code block, because chat renders prose
// as markdown, which hides link targets and HTML comments. unknown reports
// whether the hook couldn't read a title or body, and unread whether the shell,
// standard input or a missing file is the cause.
func unshown(drafts []Draft, chat []string) (missing string, unread, unknown bool) {
	var blocks []string
	for i, message := range chat {
		chat[i] = strings.ReplaceAll(message, "\r\n", "\n")
		blocks = append(blocks, codeBlocks(chat[i])...)
	}
	check := func(label string, texts []Text, places []string) string {
		for _, t := range texts {
			if !t.Known {
				unknown = true
			}
			if !t.Known && t.Source != "" {
				return label + ", which " + t.Source
			}
			if !t.Known {
				unread = true
				return label + ", which bot-sessions can't read"
			}
		}
		for _, t := range texts {
			text := strings.TrimSpace(strings.ReplaceAll(t.Text, "\r\n", "\n"))
			if !slices.ContainsFunc(places, func(p string) bool { return strings.Contains(p, text) }) {
				return label
			}
		}
		return ""
	}
	if len(blocks) == 0 {
		// An empty body needs no block to show it.
		blocks = []string{""}
	}
	var parts []string
	for _, d := range drafts {
		var lacks []string
		for _, m := range []string{check("title", d.Titles, chat), check("body", d.Bodies, blocks)} {
			if m != "" {
				lacks = append(lacks, m)
			}
		}
		if len(lacks) > 0 {
			parts = append(parts, "Action: "+d.Action+"\nRepository: "+d.Repo+"\nMissing: "+strings.Join(lacks, "; "))
		}
	}
	return strings.Join(parts, "\n\n"), unread, unknown
}

// codeBlocks returns the content of each fenced code block in markdown, by
// the CommonMark fence rules. A fence may sit indented under a list item, so
// any indent of spaces opens one, and each content line loses up to as many
// leading spaces as its opening fence had. A fence left open runs to the end
// of markdown. An HTML comment that starts a line runs through the line that
// holds -->, and chat hides it, so a fence inside it counts as none.
func codeBlocks(markdown string) []string {
	var blocks []string
	var content []string
	var fence string // the opening fence's characters, or "" outside a block
	indent := 0
	comment := false
	for _, line := range strings.Split(markdown, "\n") {
		trimmed := strings.TrimLeft(line, " ")
		if comment {
			comment = !strings.Contains(line, "-->")
			continue
		}
		if fence == "" {
			if strings.HasPrefix(trimmed, "<!--") {
				comment = !strings.Contains(trimmed[len("<!--"):], "-->")
				continue
			}
			if f := openingFence(trimmed); f != "" {
				fence, indent, content = f, len(line)-len(trimmed), nil
			}
			continue
		}
		if strings.HasPrefix(trimmed, fence) && strings.Trim(strings.TrimLeft(trimmed, fence[:1]), " \t") == "" {
			blocks = append(blocks, strings.Join(content, "\n"))
			fence = ""
			continue
		}
		lead := len(line) - len(trimmed)
		content = append(content, line[min(lead, indent):])
	}
	if fence != "" {
		blocks = append(blocks, strings.Join(content, "\n"))
	}
	return blocks
}

// openingFence returns the run of three or more backticks or tildes that
// opens a code block at the start of line, or "" when line opens none. A
// backtick fence's info string can't hold a backtick.
func openingFence(line string) string {
	if line == "" || (line[0] != '`' && line[0] != '~') {
		return ""
	}
	n := len(line) - len(strings.TrimLeft(line, line[:1]))
	if n < 3 || (line[0] == '`' && strings.Contains(line[n:], "`")) {
		return ""
	}
	return line[:n]
}
