package main

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"
)

//go:embed rules.md
var embeddedRules string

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

// rulesBlock is the embedded shared rules, with planFile filled in, between
// markers naming version.
func rulesBlock(version, planFile string) string {
	return buildRulesBlock(renderRules(embeddedRules, planFile), version)
}

// rulesBody is the text rulesBlock puts between the markers, in the form
// findRulesBlock reports it.
func rulesBody(planFile string) string {
	return normalizeRules(renderRules(embeddedRules, planFile)) + "\n"
}

// renderRules fills the {planFile} and {planDir} placeholders. planFile names
// the issue number {n}, which the rules call N.
func renderRules(rules, planFile string) string {
	file := strings.ReplaceAll(planFile, "{n}", "N")
	return strings.NewReplacer(
		"{planFile}", file,
		"{planDir}", path.Dir(file)+"/",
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
