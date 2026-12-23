// Package changelog builds and prints the sections of CHANGELOG.md.
//
// Cut writes a tag's section, which lists the issues closed by the pull
// requests merged since the previous tag. Cut stops when the previous tag
// lacks newer merged pull requests or when the tag fails to follow the
// previous tag. Notes returns a section's body, which the release workflow
// publishes as the release notes.
package changelog

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/gh"
	"github.com/joshwlivingston/bot-sessions/internal/git"
	"github.com/joshwlivingston/bot-sessions/internal/release"
)

// Path is the changelog's path in the repository.
const Path = "CHANGELOG.md"

// Fetch asks GitHub for the repository's URL and the issues that the pull
// requests close.
type Fetch func(prs []int) (string, []gh.ClosedIssue, error)

// Notes returns tag's section without its heading.
func Notes(dir, tag string) (string, error) {
	text, err := readChangelog(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return extractNotes(text, tag)
}

// Cut writes tag's section, from the pull requests merged before HEAD,
// into the repository at dir.
func Cut(dir string, fetch Fetch, tag string) error {
	logRange := "HEAD"
	// Without a previous tag, git describe fails and the range starts at
	// the root commit.
	prev, err := (git.Git{}).Output(dir, "describe", "--tags", "--abbrev=0", "--exclude", tag, "HEAD")
	first := err != nil
	if !first {
		logRange = prev + "..HEAD"
		if err := nextVersion(prev, tag); err != nil {
			return err
		}
	}
	subjects, err := (git.Git{}).Subjects(dir, logRange)
	if err != nil {
		return err
	}
	prs := prNumbers(subjects)
	if !first && len(prs) == 0 {
		return fmt.Errorf("no pull requests merged since %s", prev)
	}
	repoURL, issues, err := fetch(prs)
	if err != nil {
		return err
	}
	if first {
		issues = featuresOnly(issues)
	}
	old, err := readChangelog(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	updated := insertSection(old, renderSection(tag, repoURL, issues))
	return os.WriteFile(filepath.Join(dir, Path), []byte(updated), 0o644)
}

// nextVersion accepts tag when it follows prev without skipping a version.
func nextVersion(prev, tag string) error {
	p, okP := release.Parse(prev)
	t, okT := release.Parse(tag)
	for _, c := range []struct {
		s  string
		ok bool
	}{{prev, okP}, {tag, okT}} {
		if !c.ok {
			return fmt.Errorf("%s lacks the form v<major>.<minor>.<patch>[-alpha|-beta|-rc]", c.s)
		}
	}
	if tag == prev {
		return fmt.Errorf("%s repeats the previous tag", tag)
	}
	if t.Before(p) {
		return fmt.Errorf("%s comes before %s", tag, prev)
	}
	if t.Core == p.Core {
		return nil
	}
	bumps := [][3]int{
		{p.Core[0], p.Core[1], p.Core[2] + 1},
		{p.Core[0], p.Core[1] + 1, 0},
		{p.Core[0] + 1, 0, 0},
	}
	for _, b := range bumps {
		if t.Core == b {
			return nil
		}
	}
	return fmt.Errorf("%s skips a version after %s", tag, prev)
}

func readChangelog(dir string) (string, error) {
	b, err := os.ReadFile(filepath.Join(dir, Path))
	return strings.ReplaceAll(string(b), "\r\n", "\n"), err
}

var prSuffix = regexp.MustCompile(`\(#(\d+)\)$`)

// prNumbers reads the pull request numbers that squash merges append to
// their subjects.
func prNumbers(subjects []string) []int {
	var numbers []int
	for _, s := range subjects {
		m := prSuffix.FindStringSubmatch(strings.TrimSpace(s))
		if m == nil {
			continue
		}
		var n int
		_, _ = fmt.Sscan(m[1], &n)
		numbers = append(numbers, n)
	}
	return numbers
}

// issue is an issue that a released pull request closes.
type issue = gh.ClosedIssue

// groups maps labels to headings, in the order the headings appear.
var groups = []struct{ label, heading string }{
	{"breaking", "Breaking changes"},
	{"feat", "Features"},
	{"bug", "Fixes"},
	{"docs", "Documentation"},
	{"perf", "Performance"},
	{"refactor", "Refactoring"},
	{"style", "Style"},
	{"test", "Tests"},
	{"ci", "CI"},
	{"chore", "Chores"},
}

const otherHeading = "Other"

func groupOf(is issue) string {
	for _, g := range groups {
		for _, l := range is.Labels {
			if l == g.label {
				return g.heading
			}
		}
	}
	return otherHeading
}

// featuresOnly keeps the issues labeled feat, with feat as their only label.
// A first release lists only features, because its fixes repair code that was
// never released. Its features break nothing either, so none of them belongs
// under "Breaking changes".
func featuresOnly(issues []issue) []issue {
	var kept []issue
	for _, is := range issues {
		if slices.Contains(is.Labels, "feat") {
			is.Labels = []string{"feat"}
			kept = append(kept, is)
		}
	}
	return kept
}

// commands lists the command paths under bot-sessions, plus the old names
// that issue titles still use. TestChangelogWrapsEveryCommand in the root
// package fails when a registered command is missing.
var commands = []string{
	// Registered commands.
	"approval", "approval serve", "approve", "build", "doctor", "draft",
	"end", "interrupt", "issue", "merge", "opt-in", "plan", "prune",
	"queue", "release", "render-plan", "replan", "restart", "review",
	"review-branch", "review-gate", "rules", "rules added", "rules export",
	"rules list", "session", "session-hook", "sessions", "setup", "show",
	"status", "submit", "test", "wait",
	// Old names.
	"add-ci", "add-hook", "check", "continue", "guard", "init",
	"issue draft", "launch", "start", "sync",
}

// command matches bot-sessions as a whole word, with its command path and
// each following flag, all-capitals placeholder and <placeholder>.
var command = func() *regexp.Regexp {
	paths := slices.Clone(commands)
	// Go's regexp tries alternatives in order, so the longest path comes
	// first: rules list before rules, and session-hook before session.
	sort.Slice(paths, func(i, j int) bool {
		if len(paths[i]) != len(paths[j]) {
			return len(paths[i]) > len(paths[j])
		}
		return paths[i] < paths[j]
	})
	for i, p := range paths {
		paths[i] = regexp.QuoteMeta(p)
	}
	return regexp.MustCompile(`(^|[^\w./-])(bot-sessions(?: (?:` + strings.Join(paths, "|") + `))?(?: (?:--?\w[\w-]*|[A-Z][A-Z0-9_/]*|<[^>\s]+>))*)($|[^\w./-])`)
}()

// CodeSpans wraps the commands in an issue's title in backticks. Text that
// is already in a code span stays as it is.
func CodeSpans(title string) string {
	parts := strings.Split(title, "`")
	for i := 0; i < len(parts); i += 2 {
		parts[i] = command.ReplaceAllString(parts[i], "$1`$2`$3")
	}
	return strings.Join(parts, "`")
}

// renderSection lists each issue once, grouped by label and sorted by number.
func renderSection(heading, repoURL string, issues []issue) string {
	byGroup := map[string][]issue{}
	seen := map[int]bool{}
	for _, is := range issues {
		if seen[is.Number] {
			continue
		}
		seen[is.Number] = true
		g := groupOf(is)
		byGroup[g] = append(byGroup[g], is)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "## %s\n", heading)
	headings := make([]string, 0, len(groups)+1)
	for _, g := range groups {
		headings = append(headings, g.heading)
	}
	headings = append(headings, otherHeading)
	for _, h := range headings {
		list := byGroup[h]
		if len(list) == 0 {
			continue
		}
		sort.Slice(list, func(i, j int) bool { return list[i].Number < list[j].Number })
		fmt.Fprintf(&b, "\n### %s\n\n", h)
		for _, is := range list {
			fmt.Fprintf(&b, "- %s ([#%d](%s/issues/%d)).\n", CodeSpans(is.Title), is.Number, strings.TrimSuffix(repoURL, "/"), is.Number)
		}
	}
	return b.String()
}

type section struct {
	heading string
	text    string
}

// splitChangelog separates the text before the first release from the
// release sections.
func splitChangelog(text string) (string, []section) {
	var preamble strings.Builder
	var sections []section
	for _, line := range strings.SplitAfter(text, "\n") {
		if h, ok := strings.CutPrefix(line, "## "); ok {
			sections = append(sections, section{heading: strings.TrimSpace(h)})
		}
		if len(sections) == 0 {
			preamble.WriteString(line)
		} else {
			sections[len(sections)-1].text += line
		}
	}
	return preamble.String(), sections
}

// insertSection replaces the section with the same heading, or else adds
// the section above the newest release.
func insertSection(changelog, sec string) string {
	preamble, sections := splitChangelog(changelog)
	if strings.TrimSpace(preamble) == "" {
		preamble = "# Changelog\n"
	}
	heading := strings.TrimSpace(strings.TrimPrefix(strings.SplitN(sec, "\n", 2)[0], "## "))
	at := -1
	for i, s := range sections {
		if s.heading == heading {
			at = i
			break
		}
	}
	if at >= 0 {
		sections[at].text = sec
	} else {
		sections = append([]section{{heading: heading, text: sec}}, sections...)
	}
	parts := []string{strings.TrimRight(preamble, "\n")}
	for _, s := range sections {
		parts = append(parts, strings.TrimRight(s.text, "\n"))
	}
	return strings.Join(parts, "\n\n") + "\n"
}

// extractNotes returns the tag's section without its heading.
func extractNotes(changelog, tag string) (string, error) {
	_, sections := splitChangelog(changelog)
	for _, s := range sections {
		if s.heading == tag {
			_, body, _ := strings.Cut(s.text, "\n")
			return strings.Trim(body, "\n") + "\n", nil
		}
	}
	return "", fmt.Errorf("%s lacks a section for %s", Path, tag)
}
