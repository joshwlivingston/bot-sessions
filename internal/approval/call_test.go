package approval

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/chatcheck"
	"github.com/joshwlivingston/bot-sessions/internal/words"
)

func TestReadCall(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	read := func(command, dir string) (Call, error) {
		raw, _ := json.Marshal(map[string]string{"dir": dir, "command": command})
		return ReadCall(raw)
	}
	for command, want := range map[string][]string{
		"bot-sessions merge 157":                                          {"merge", "157"},
		`bot-sessions -C C:\projects\app merge 157`:                       {"-C", `C:\projects\app`, "merge", "157"},
		`bot-sessions issue --title "Fix the prompt" --body-file body.md`: {"issue", "--title", "Fix the prompt", "--body-file", "body.md"},
	} {
		got, err := read(command, dir)
		if err != nil || got.Dir != dir || !slices.Equal(got.Args, want) {
			t.Errorf("ReadCall(%q) = %q, %q, %v, want %q", command, got.Dir, got.Args, err, want)
		}
	}
	usage := "the run tool needs dir, the absolute folder that the command runs in, and command, the command line that starts with bot-sessions, such as bot-sessions -C C:/projects/app merge 157"
	for _, tt := range []struct{ command, dir, want string }{
		{"gh issue list", dir, usage},
		{"merge 157", dir, usage},
		{"bot-sessions", dir, usage},
		{`bot-sessions issue --title "Fix it`, dir, `command has an unclosed " quote. ` + usage},
		{"bot-sessions merge 157", "app", usage},
	} {
		if _, err := read(tt.command, tt.dir); err == nil || err.Error() != tt.want {
			t.Errorf("ReadCall(%q, %q) = %v, want error %q", tt.command, tt.dir, err, tt.want)
		}
	}
}

func TestShowLine(t *testing.T) {
	t.Parallel()
	for command, want := range map[string]string{
		"bot-sessions submit 709":                                         "bot-sessions show submit 709",
		"bot-sessions -C C:/projects/app submit 709":                      "bot-sessions -C C:/projects/app show submit 709",
		`bot-sessions issue --title "Fix the prompt" --body-file body.md`: "bot-sessions show issue --title 'Fix the prompt' --body-file body.md",
		`bot-sessions issue --title "It's \"x\" in C:\a b"`:               `bot-sessions show issue --title "It's \"x\" in C:\\a b"`,
	} {
		raw, _ := json.Marshal(map[string]string{"dir": t.TempDir(), "command": command})
		c, err := ReadCall(raw)
		if err != nil {
			t.Fatal(err)
		}
		got := c.ShowLine()
		if got != want {
			t.Errorf("ShowLine(%q) = %q, want %q", command, got, want)
		}
		back, err := words.Split("command", got)
		back = slices.DeleteFunc(back, func(w string) bool { return w == ShowCommand })
		if err != nil || !slices.Equal(back, append([]string{"bot-sessions"}, c.Args...)) {
			t.Errorf("Split(%q) without show = %q, %v, want bot-sessions and %q", got, back, err, c.Args)
		}
	}
}

func TestReadCallText(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	text, _ := json.Marshal(map[string]string{"dir": dir, "command": "bot-sessions merge 4"})
	raw, _ := json.Marshal(string(text))
	if got, err := ReadCall(raw); err != nil || strings.Join(got.Args, " ") != "merge 4" {
		t.Errorf("ReadCall(%s) = %q, %v, want merge 4", raw, got.Args, err)
	}
}

func TestUnreadable(t *testing.T) {
	t.Parallel()
	known := []chatcheck.Text{{Text: "T", Known: true}}
	for _, tc := range []struct {
		name string
		a    Action
		want string
	}{
		{"readable", Action{Args: []string{"issue"}, Drafts: []chatcheck.Draft{{Titles: known, Bodies: known}}}, ""},
		{"submit without resolved issues", Action{Args: []string{"submit", "3"}, Drafts: []chatcheck.Draft{{Titles: known, Bodies: known}}}, ""},
		{"shell", Action{Args: []string{"issue"}, Drafts: []chatcheck.Draft{{Titles: known, Bodies: []chatcheck.Text{{}}}}}, chatcheck.DenyUnknown + " " + chatcheck.DenyUnread},
		{"source", Action{Args: []string{"submit", "3"}, Targets: Targets{Issues: []int{3}}, Drafts: []chatcheck.Draft{{Titles: []chatcheck.Text{{Source: "comes from /r/plans/3.pr.md, which bot-sessions can't read"}}}}}, chatcheck.DenyUnknown + " Its title or body comes from /r/plans/3.pr.md, which bot-sessions can't read."},
		{"draft file", Action{Args: []string{"draft", "--file", "x.md"}, Targets: Targets{Files: map[string]string{}}}, chatcheck.DenyUnknown + " Pass --file a file that bot-sessions can read."},
	} {
		if got := Unreadable(tc.a); got != tc.want {
			t.Errorf("%s: Unreadable = %q, want %q", tc.name, got, tc.want)
		}
	}
}
