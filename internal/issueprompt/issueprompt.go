// Package issueprompt describes what bot-sessions issue files, for the
// prompt that asks the maintainer before the command runs.
package issueprompt

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/chatcheck"
	"github.com/joshwlivingston/bot-sessions/internal/git"
	"github.com/joshwlivingston/bot-sessions/internal/issueflags"
	"github.com/spf13/pflag"
)

// Call is one bot-sessions issue command.
type Call struct {
	// Args are the words after issue.
	Args []string
	// Dir is the folder that bot-sessions runs in.
	Dir string
	// Body returns the text of the body file, or a line that says why the
	// prompt can't show it. known reports whether the text was read.
	Body func(file string) (text string, known bool)
}

// Describe returns the prompt for call: the repository, then the title,
// labels, body, blockers and parent that it files, and its draft. It returns
// "" for --help, which files nothing. The draft is nil when the arguments
// don't parse.
func Describe(call Call) (prompt string, draft *chatcheck.Draft) {
	p := &promptLines{}
	p.add("Action", "bot-sessions issue")
	req, err := issueflags.Parse(call.Args)
	switch {
	case errors.Is(err, pflag.ErrHelp):
		return "", nil
	case err != nil:
		p.add("Problem", fmt.Sprintf("the arguments don't parse (%v), so the command files nothing", err))
		return p.String(), nil
	}
	repo := issueRepo(req.Repo, call.Dir)
	p.add("Repository", repo)
	p.add("Title", req.Title)
	var details []string
	if len(req.Labels) > 0 {
		details = append(details, "Labels: "+strings.Join(req.Labels, ", "))
		p.add("Labels", strings.Join(req.Labels, ", "))
	}
	text, known := call.Body(req.BodyFile)
	p.addText("Body (from "+req.BodyFile+")", text)
	if len(req.Blockers) > 0 {
		var refs []string
		for _, b := range req.Blockers {
			refs = append(refs, b.String())
		}
		details = append(details, "Blocked by: "+strings.Join(refs, ", "))
		p.add("Blocked by", strings.Join(refs, ", "))
	}
	if req.Parent != "" {
		details = append(details, "Parent: #"+req.Parent)
		p.add("Parent", "#"+req.Parent)
	}
	return p.String(), &chatcheck.Draft{Action: "bot-sessions issue", Repo: repo, Details: details, Titles: []chatcheck.Text{{Text: req.Title, Known: true}}, Bodies: []chatcheck.Text{{Text: text, Known: known}}}
}

// issueRepo names the repository that bot-sessions issue files in,
// without a network call. The repository comes from, in order: repo from
// --repo, the GH_REPO environment variable, and the remotes in dir.
func issueRepo(repo, dir string) string {
	switch {
	case repo != "":
		return repo
	case os.Getenv("GH_REPO") != "":
		return os.Getenv("GH_REPO")
	}
	return defaultRepo(dir)
}

// defaultRepo is the repository gh picks from the remotes in dir: the one
// saved by gh repo set-default, then the upstream, github and origin
// remotes, in that order. It names where the repository came from.
func defaultRepo(dir string) string {
	entries, _ := (git.Git{}).ConfigMatches(dir, `^remote\..*\.gh-resolved$`)
	for _, e := range entries {
		remote := strings.TrimSuffix(strings.TrimPrefix(e.Key, "remote."), ".gh-resolved")
		value := e.Value
		if value == "base" {
			value = (git.Git{}).RemoteRepo(dir, remote)
		}
		if value != "" {
			return value + " (set with gh repo set-default)"
		}
	}
	for _, remote := range []string{"upstream", "github", "origin"} {
		if r := (git.Git{}).RemoteRepo(dir, remote); r != "" {
			return r + " (from the " + remote + " remote)"
		}
	}
	return "unknown; gh picks it from the folder " + dir
}

// promptLines builds a permission prompt's text, one labeled line at a
// time.
type promptLines struct {
	lines []string
}

func (p *promptLines) add(label string, values ...string) {
	for _, v := range values {
		p.lines = append(p.lines, label+": "+v)
	}
}

// addText adds label on its own line and text in full below it.
func (p *promptLines) addText(label, text string) {
	// The prompt shows a carriage return as a stray character.
	text = strings.ReplaceAll(text, "\r\n", "\n")
	p.lines = append(p.lines, label+":", strings.TrimRight(text, "\r\n"))
}

func (p *promptLines) String() string {
	return strings.Join(p.lines, "\n")
}
