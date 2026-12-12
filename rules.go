package main

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/gitremote"
)

//go:embed rules.md
var embeddedRules string

//go:embed rules/1.md rules/2.md rules/3.md
var rulePartFiles embed.FS

// ruleParts returns the parts of the shared rules, before rendering. Each
// SessionStart hook prints one part, because Claude Code shows a hook's
// output over 10,000 characters only as a preview.
func ruleParts() []string {
	var parts []string
	for i := 1; ; i++ {
		data, err := rulePartFiles.ReadFile(fmt.Sprintf("rules/%d.md", i))
		if err != nil {
			return parts
		}
		parts = append(parts, string(data))
	}
}

//go:embed rules
var rulesFolder embed.FS

// rulesHistory holds rules.md as each release shipped it, named <version>.md.
// Tests replace it.
var rulesHistory = func() fs.FS {
	sub, err := fs.Sub(rulesFolder, "rules")
	if err != nil {
		panic(err)
	}
	return sub
}()

// storedRules returns the shared rules that version shipped with, before
// rendering.
func storedRules(version string) (string, bool) {
	data, err := fs.ReadFile(rulesHistory, version+".md")
	if err != nil {
		return "", false
	}
	return string(data), true
}

const (
	beginMarkerPrefix = "<!-- bot-sessions:begin version="
	beginMarkerSuffix = " -->"
	endMarker         = "<!-- bot-sessions:end -->"
)

// rulesParams holds the values that fill the shared rules' placeholders.
type rulesParams struct {
	PlanFile       string
	PushRemote     string
	UpstreamRemote string
	BaseBranch     string
	// UpstreamRepo is the upstream repository's owner/name.
	UpstreamRepo string
}

// unknownRepo fills {upstreamRepo} when the upstream remote's URL names no
// GitHub repository. It reads as a value for the agent to fill in, as <path>
// does. gh would reject {owner}/{repo} in --repo.
const unknownRepo = "<owner>/<repo>"

// rulesParamsFor reads the placeholder values for the repository at root.
// BaseBranch is base when <remote>/HEAD is unset, which is common: a remote
// added by hand and many CI checkouts lack it.
func rulesParamsFor(root string, cfg Config, base string) rulesParams {
	repo := gitremote.Repo(root, cfg.UpstreamRemote)
	if repo == "" {
		repo = unknownRepo
	}
	if b, ok := remoteDefaultBranch(root, cfg.UpstreamRemote); ok {
		base = b
	}
	return rulesParams{
		PlanFile:       cfg.PlanFile,
		PushRemote:     cfg.PushRemote,
		UpstreamRemote: cfg.UpstreamRemote,
		BaseBranch:     base,
		UpstreamRepo:   repo,
	}
}

// remoteDefaultBranch is remote's default branch. It reports false when
// <remote>/HEAD is unset.
func remoteDefaultBranch(dir, remote string) (string, bool) {
	ref, err := gitOutput(dir, "symbolic-ref", "-q", "--short", "refs/remotes/"+remote+"/HEAD")
	if err != nil {
		return "", false
	}
	return strings.TrimPrefix(ref, remote+"/"), true
}

// rulesBlock is the embedded shared rules, with the placeholders filled in,
// between markers naming version.
func rulesBlock(version string, p rulesParams) string {
	return buildRulesBlock(renderRules(embeddedRules, p), version)
}

// rulesBody is the text rulesBlock puts between the markers, in the form
// findRulesBlock reports it.
func rulesBody(p rulesParams) string {
	return normalizeRules(renderRules(embeddedRules, p)) + "\n"
}

// placeholders lists the names that renderRules fills. {planDir} follows
// from {planFile}.
var placeholders = []string{"planFile", "planDir", "pushRemote", "upstreamRemote", "baseBranch", "upstreamRepo"}

// renderRules fills the placeholders. The plan file names the issue number
// {n}, which the rules call N.
func renderRules(rules string, p rulesParams) string {
	file := strings.ReplaceAll(p.PlanFile, "{n}", "N")
	return strings.NewReplacer(
		"{planFile}", file,
		"{planDir}", path.Dir(file)+"/",
		"{pushRemote}", p.PushRemote,
		"{upstreamRemote}", p.UpstreamRemote,
		"{baseBranch}", p.BaseBranch,
		"{upstreamRepo}", p.UpstreamRepo,
	).Replace(rules)
}

func buildRulesBlock(rules, version string) string {
	return beginMarkerPrefix + version + beginMarkerSuffix + "\n" + normalizeRules(rules) + "\n" + endMarker + "\n"
}

// normalizeRules normalizes line endings so a Windows checkout of rules.md
// embeds the same bytes as any other checkout.
func normalizeRules(rules string) string {
	return strings.TrimRight(strings.ReplaceAll(rules, "\r\n", "\n"), "\n")
}

// rulesSpan is a rules block found in a file. Start and End are byte offsets
// in the searched text; End is past the end marker's line ending.
type rulesSpan struct {
	Version string
	Body    string
	Start   int
	End     int
}

var errNoRulesBlock = errors.New("no bot-sessions rules block")

const conflictMarker = "<<<<<<<"

// conflictLines returns the line number in text of each line in the block
// that starts a merge conflict.
func conflictLines(text string, span rulesSpan) []int {
	var lines []int
	// The body starts on the line after the begin marker.
	first := strings.Count(text[:span.Start], "\n") + 2
	for i, line := range strings.Split(span.Body, "\n") {
		if strings.HasPrefix(line, conflictMarker) {
			lines = append(lines, first+i)
		}
	}
	return lines
}

func findRulesBlock(text string) (rulesSpan, error) {
	start := strings.Index(text, beginMarkerPrefix)
	if start < 0 {
		return rulesSpan{}, errNoRulesBlock
	}
	lineEnd := strings.IndexByte(text[start:], '\n')
	if lineEnd < 0 {
		return rulesSpan{}, errors.New("bot-sessions begin marker has no end marker")
	}
	beginLine := strings.TrimRight(text[start:start+lineEnd], "\r")
	if !strings.HasSuffix(beginLine, beginMarkerSuffix) {
		return rulesSpan{}, fmt.Errorf("malformed bot-sessions begin marker %q", beginLine)
	}
	version := strings.TrimSuffix(strings.TrimPrefix(beginLine, beginMarkerPrefix), beginMarkerSuffix)
	bodyStart := start + lineEnd + 1
	endRel := strings.Index(text[bodyStart:], endMarker)
	if endRel < 0 {
		return rulesSpan{}, errors.New("bot-sessions begin marker has no end marker")
	}
	end := bodyStart + endRel + len(endMarker)
	if strings.HasPrefix(text[end:], "\r\n") {
		end += 2
	} else if strings.HasPrefix(text[end:], "\n") {
		end++
	}
	body := strings.ReplaceAll(text[bodyStart:bodyStart+endRel], "\r\n", "\n")
	return rulesSpan{Version: version, Body: body, Start: start, End: end}, nil
}
