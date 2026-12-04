package main

import (
	_ "embed"
	"errors"
	"fmt"
	"strings"
)

//go:embed rules.md
var embeddedRules string

const (
	beginMarkerPrefix = "<!-- bot-sessions:begin version="
	beginMarkerSuffix = " -->"
	endMarker         = "<!-- bot-sessions:end -->"
)

// rulesBlock is the embedded shared rules between markers naming version.
func rulesBlock(version string) string {
	return buildRulesBlock(embeddedRules, version)
}

// buildRulesBlock normalizes line endings so a Windows checkout of rules.md
// embeds the same bytes as any other checkout.
func buildRulesBlock(rules, version string) string {
	body := strings.TrimRight(strings.ReplaceAll(rules, "\r\n", "\n"), "\n")
	return beginMarkerPrefix + version + beginMarkerSuffix + "\n" + body + "\n" + endMarker + "\n"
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
