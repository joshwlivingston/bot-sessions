// Package chatcheck checks that the chat in the current turn showed the
// title and body that a bot-sessions command sends, and the plan that it
// approves, before the permission prompt asks for it.
package chatcheck

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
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

// DenyUnshown starts the hook's denial on every run while the turn's chat
// lacks a command's title or body. The agent never sees a warning in the
// permission prompt, but it sees a denial.
const DenyUnshown = "bot-sessions approval blocked this write, because the chat in this turn lacks its exact title or body. Run the command that the Next line names with the run tool, then call the run tool again with the same arguments."

// DenySummary takes the place of DenyUnshown when the turn holds a summary.
// Claude Code can save a one-sentence summary in place of the text that the
// agent writes before a tool call, and the chat shows only that summary.
const DenySummary = "bot-sessions approval blocked this write, because the chat in this turn lacks its exact title or body. Claude Code saved a summary in place of the message that showed the draft. Run the command that the Next line names with the run tool, then call the run tool again with the same arguments."

// DenyUnshownPlan starts the hook's denial on every run while the turn's chat
// lacks a plan that a command approves. A tool result stays hidden from the
// maintainer, who reads the plan only in chat or in bot-sessions show's
// message.
const DenyUnshownPlan = "bot-sessions approval blocked this command, because the chat in this turn lacks the plan that the Missing line names. Run the command that the Next line names with the run tool, then call the run tool again with the same arguments."

// DenyUnknown is the hook's message when a write's title or body is one that
// the hook can't read, so neither the chat nor the prompt can show it.
const DenyUnknown = "bot-sessions approval blocked this write, because it can't read the write's title or body, and the permission prompt must show the full text. A Missing entry with a which clause names text that bot-sessions can't read."

// DenyUnread follows DenyUnknown when the hook can't read a title or body, so
// no chat can show it.
const DenyUnread = "bot-sessions approval can't read a title or body that the shell expands, that comes from standard input, or that comes from a file it can't read. Pass each one as quoted text, or write the body to a file first: in Bash with a quoted here-document, or in PowerShell with an @'...'@ here-string piped to Set-Content."

// Check reads the current turn's chat from the transcript at path and
// compares it with drafts. It returns the text that starts the permission
// prompt, or "" when the chat shows every draft. denied is true when
// text is the whole denial.
//
// When deny is set, Check denies on every run while the chat lacks a draft.
// Otherwise it warns. Check denies on every run while the chat lacks a plan,
// whatever deny is. A title, body and plan that shown reports count as shown,
// whatever the chat holds. shown may be nil. next is the command that shows
// the drafts. A denial names it on a Next line for each draft whose plan the
// chat lacks, and, when deny is set, for each draft whose title or body the
// chat lacks.
func Check(path string, drafts []Draft, deny bool, shown func(Draft) bool, next string, read func(path string) (agent.Turn, error)) (text string, denied bool) {
	drafts = unshownDrafts(drafts, shown)
	if len(drafts) == 0 {
		return "", false
	}
	if path == "" {
		return NoChatWarning, false
	}
	r, err := chatMissing(path, drafts, next, deny, Wait, read)
	switch {
	case err != nil:
		return NoChatWarning, false
	case r.unknown:
		msg := DenyUnknown
		if r.unread {
			msg += " " + DenyUnread
		}
		return msg + "\n\n" + r.missing, true
	case r.plan:
		msg := DenyUnshownPlan
		if deny && r.text {
			msg += " " + r.denyUnshown()
		}
		return msg + "\n\n" + r.missing, true
	case r.missing != "" && deny:
		return r.denyUnshown() + "\n\n" + r.missing, true
	case r.missing != "":
		return UnshownWarning + "\n\n" + r.missing, false
	}
	return "", false
}

// unshownDrafts returns drafts without the titles, bodies and plans that
// shown reports. A draft with a title or body that bot-sessions can't read
// stays, because nobody saw that text.
func unshownDrafts(drafts []Draft, shown func(Draft) bool) []Draft {
	var left []Draft
	for _, d := range drafts {
		if shown != nil && known(d) && shown(d) {
			d.Titles, d.Bodies, d.Plans = nil, nil, nil
		}
		if len(d.Titles)+len(d.Bodies)+len(d.Plans) > 0 {
			left = append(left, d)
		}
	}
	return left
}

// known reports whether bot-sessions read each of d's titles and bodies.
func known(d Draft) bool {
	for _, t := range append(slices.Clone(d.Titles), d.Bodies...) {
		if !t.Known {
			return false
		}
	}
	return true
}

// Wait is how long Check waits for the transcript to show a draft.
// Claude Code can write a text block that the chat showed to the transcript
// seconds after the next tool's hook starts.
var Wait = 5 * time.Second

// chatMissing reads the current turn's chat from the transcript at path and
// describes each draft it lacks, as unshown does. While a draft that the hook
// can read is missing, it reads the transcript again every 100 ms until wait
// has passed.
func chatMissing(path string, drafts []Draft, next string, deny bool, wait time.Duration, read func(path string) (agent.Turn, error)) (gaps, error) {
	deadline := time.Now().Add(wait)
	for {
		turn, err := read(path)
		if err != nil {
			return gaps{}, err
		}
		r := unshown(drafts, turn.Texts, next, deny)
		r.summary = len(turn.Summaries) > 0
		if r.missing == "" || r.unknown || !time.Now().Before(deadline) {
			return r, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// Draft is the text that one bot-sessions command sends to GitHub, or the
// plans that it approves, which the chat must show before the command runs.
type Draft struct {
	Action, Repo string
	// Details are the lines that the draft shows besides its title and
	// body, such as "Labels: feat" or "Base: main".
	Details []string
	Titles  []Text
	Bodies  []Text
	Plans   []Plan
}

// Markdown shows d for the maintainer: the action, the repository, each
// detail and each title, one per line, then each body in a fenced code block,
// then each plan as render-plan printed it. Each fence is one backtick longer
// than the longest run of backticks in its body, so a code block inside the
// body stays inside it.
func Markdown(d Draft) string {
	lines := []string{"Action: " + d.Action, "Repository: " + d.Repo}
	lines = append(lines, d.Details...)
	for _, t := range d.Titles {
		lines = append(lines, "Title: "+t.Text)
	}
	for _, b := range d.Bodies {
		body := strings.TrimRight(strings.ReplaceAll(b.Text, "\r\n", "\n"), "\n")
		fence := strings.Repeat("`", max(3, longestBacktickRun(body)+1))
		lines = append(lines, "", fence, body, fence)
	}
	for _, p := range d.Plans {
		lines = append(lines, "", strings.TrimRight(strings.ReplaceAll(p.Text, "\r\n", "\n"), "\n"))
	}
	return strings.Join(lines, "\n") + "\n"
}

// longestBacktickRun is the length of the longest run of backticks in s.
func longestBacktickRun(s string) int {
	longest, run := 0, 0
	for _, c := range s {
		if c == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	return longest
}

// DraftHash identifies d's action, repository, details, titles, bodies and
// plans. A draft whose text changes gets another hash. A draft without plans
// keeps the hash that it had before plans counted.
func DraftHash(d Draft) string {
	fields := []any{d.Action, d.Repo, d.Details, d.Titles, d.Bodies}
	if len(d.Plans) > 0 {
		fields = append(fields, d.Plans)
	}
	data, _ := json.Marshal(fields)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

// Plan is a rendered plan that a command approves.
type Plan struct {
	// Path is the plan file's full path.
	Path, Text string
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

// gaps describes what the chat lacks. missing describes each draft whose
// title, body or plan the chat lacks, or is "" when it shows them all.
// unknown reports whether the hook couldn't read a title or body, and unread
// whether the shell, standard input or a missing file is the cause. plan
// reports whether the chat lacks a plan, and text whether it lacks a title or
// body. summary reports whether the turn holds a summary in place of the
// agent's text.
type gaps struct {
	missing                              string
	unread, unknown, plan, text, summary bool
}

// denyUnshown returns the denial for a title or body that the chat lacks.
func (r gaps) denyUnshown() string {
	if r.summary {
		return DenySummary
	}
	return DenyUnshown
}

// unshown compares drafts with chat's messages. A title or a plan counts
// anywhere in one message. A plan is markdown that the agent shows as
// render-plan printed it. A body counts only inside one fenced code block,
// because chat renders prose as markdown, which hides link targets and HTML
// comments. Each draft that lacks a plan gets a Next line that names next,
// and so does each draft that lacks a title or body when deny is set.
func unshown(drafts []Draft, chat []string, next string, deny bool) (r gaps) {
	var blocks []string
	for i, message := range chat {
		chat[i] = strings.ReplaceAll(message, "\r\n", "\n")
		blocks = append(blocks, CodeBlocks(chat[i])...)
	}
	check := func(label string, texts []Text, places []string) string {
		for _, t := range texts {
			if !t.Known {
				r.unknown = true
			}
			if !t.Known && t.Source != "" {
				return label + ", which " + t.Source
			}
			if !t.Known {
				r.unread = true
				return label + ", which bot-sessions can't read"
			}
		}
		for _, t := range texts {
			text := strings.TrimSpace(strings.ReplaceAll(t.Text, "\r\n", "\n"))
			if !shows(places, text) {
				return label
			}
		}
		return ""
	}
	if len(blocks) == 0 {
		// An empty body needs no block to show it.
		blocks = []string{""}
	}
	// show refuses a command with any title or body that it can't read.
	if slices.ContainsFunc(drafts, func(d Draft) bool { return !known(d) }) {
		next = ""
	}
	var parts []string
	for _, d := range drafts {
		var lacks []string
		textMissing, planMissing := false, false
		for _, m := range []string{check("title", d.Titles, chat), check("body", d.Bodies, blocks)} {
			if m != "" {
				lacks = append(lacks, m)
				r.text, textMissing = true, true
			}
		}
		for _, p := range d.Plans {
			if !shows(chat, strings.TrimSpace(strings.ReplaceAll(p.Text, "\r\n", "\n"))) {
				lacks = append(lacks, "plan in "+p.Path)
				r.plan, planMissing = true, true
			}
		}
		if len(lacks) > 0 {
			part := "Action: " + d.Action + "\nRepository: " + d.Repo + "\nMissing: " + strings.Join(lacks, "; ")
			if next != "" && (planMissing || deny && textMissing) {
				part += "\nNext: " + next
			}
			parts = append(parts, part)
		}
	}
	r.missing = strings.Join(parts, "\n\n")
	return r
}

// shows reports whether one of places holds text.
func shows(places []string, text string) bool {
	return slices.ContainsFunc(places, func(p string) bool { return strings.Contains(p, text) })
}

// CodeBlocks returns the content of each fenced code block in markdown, by
// the CommonMark fence rules. A fence may sit indented under a list item, so
// any indent of spaces opens one, and each content line loses up to as many
// leading spaces as its opening fence had. A fence left open runs to the end
// of markdown. An HTML comment that starts a line runs through the line that
// holds -->, and chat hides it, so a fence inside it counts as none.
func CodeBlocks(markdown string) []string {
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
