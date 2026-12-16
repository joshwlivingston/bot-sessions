// Package issueprompt describes what bot-sessions issue create files, for
// the permission prompt that the approval hook shows before the command runs.
package issueprompt

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/chatcheck"
	"github.com/joshwlivingston/bot-sessions/internal/git"
	"github.com/joshwlivingston/bot-sessions/internal/issueflags"
	"github.com/spf13/pflag"
)

// Call is what the approval hook learns about one bot-sessions issue create
// in a shell line.
type Call struct {
	// Args are the words after issue create, and ArgExpands reports for each
	// one whether the shell expands it.
	Args       []string
	ArgExpands []bool
	// Expanded reports whether the shell changes a word from bot-sessions'
	// first argument on. The shell may split an expanded word into several
	// flags.
	Expanded bool
	// DirExpands reports whether the shell expands a word before the issue
	// word, such as a -C folder, which may move the body file.
	DirExpands bool
	// Warnings are the prompt's Warning lines.
	Warnings []string
	// EnvRepo is the repository that a GH_REPO assignment before the command
	// names, and GhRepoSet reports whether an earlier command in the line
	// sets GH_REPO.
	EnvRepo   string
	GhRepoSet bool
	// Dir is the folder that bot-sessions runs in.
	Dir string
	// Body returns the text of the body file, as the line leaves it, or a
	// line that says why the prompt can't show it. known reports whether the
	// text was read.
	Body func(file string) (text string, known bool)
}

// Describe returns the prompt for call: the repository, then the title,
// labels, body, blockers and parent that it files, and its draft. It returns
// "" for --help, which files nothing. The draft is nil when the arguments
// don't parse.
func Describe(call Call) (prompt string, draft *chatcheck.Draft) {
	p := &promptLines{}
	p.add("Action", "bot-sessions issue create")
	p.add("Warning", call.Warnings...)
	req, err := issueflags.Parse(call.Args)
	switch {
	case errors.Is(err, pflag.ErrHelp) && !call.Expanded:
		return "", nil
	case errors.Is(err, pflag.ErrHelp):
		p.add("Problem", "the arguments as written ask for help, but the expanded command may file an issue")
		return p.String(), nil
	case err != nil && call.Expanded:
		p.add("Problem", fmt.Sprintf("the arguments as written don't parse (%v)", err))
		return p.String(), nil
	case err != nil:
		p.add("Problem", fmt.Sprintf("the arguments don't parse (%v), so the command files nothing", err))
		return p.String(), nil
	}
	repo := req.Repo
	if repo == "" {
		repo = call.EnvRepo
	}
	repo = issueRepo(repo, call.GhRepoSet, call.Dir)
	p.add("Repository", repo)
	p.add("Title", req.Title)
	if len(req.Labels) > 0 {
		p.add("Labels", strings.Join(req.Labels, ", "))
	}
	text, known := call.Body(req.BodyFile)
	p.addText("Body (from "+req.BodyFile+")", text)
	title := chatcheck.Text{Text: req.Title, Known: allKnown(flagTexts(call.Args, call.ArgExpands, "--title", "-t"))}
	body := chatcheck.Text{Text: text, Known: known && !call.DirExpands && allKnown(flagTexts(call.Args, call.ArgExpands, "--body-file", "-F"))}
	if len(req.Blockers) > 0 {
		var refs []string
		for _, b := range req.Blockers {
			refs = append(refs, b.String())
		}
		p.add("Blocked by", strings.Join(refs, ", "))
	}
	if req.Parent != "" {
		p.add("Parent", "#"+req.Parent)
	}
	return p.String(), &chatcheck.Draft{Action: "bot-sessions issue create", Repo: repo, Titles: []chatcheck.Text{title}, Bodies: []chatcheck.Text{body}}
}

// issueRepo names the repository that bot-sessions issue create files in,
// without a network call. The repository comes from, in order: repo from
// --repo or a GH_REPO assignment, the GH_REPO environment variable, and the
// remotes in dir. ghRepoSet means an earlier command in the line sets
// GH_REPO, which the approval hook can't follow.
func issueRepo(repo string, ghRepoSet bool, dir string) string {
	switch {
	case repo != "":
		return repo
	case ghRepoSet:
		return "unknown; an earlier command in the line sets GH_REPO"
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

// flagTexts returns each named flag's values, in the --flag value,
// --flag=value and -fvalue forms. A value is known when expands shows that
// the shell leaves its word as written.
func flagTexts(args []string, expands []bool, names ...string) []chatcheck.Text {
	var values []chatcheck.Text
	for i := 0; i < len(args); i++ {
		for _, n := range names {
			switch {
			case args[i] == n && i+1 < len(args):
				values = append(values, chatcheck.Text{Text: args[i+1], Known: !expands[i+1]})
				i++
			case strings.HasPrefix(n, "--") && strings.HasPrefix(args[i], n+"="):
				values = append(values, chatcheck.Text{Text: args[i][len(n)+1:], Known: !expands[i]})
			case !strings.HasPrefix(n, "--") && strings.HasPrefix(args[i], n) && len(args[i]) > len(n):
				values = append(values, chatcheck.Text{Text: args[i][len(n):], Known: !expands[i]})
			default:
				continue
			}
			break
		}
	}
	return values
}

func allKnown(texts []chatcheck.Text) bool {
	return !slices.ContainsFunc(texts, func(t chatcheck.Text) bool { return !t.Known })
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
