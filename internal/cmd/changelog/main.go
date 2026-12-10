// Command changelog builds and prints the sections of CHANGELOG.md.
//
//	go run ./internal/cmd/changelog cut <heading> [<ref>]
//	go run ./internal/cmd/changelog notes <tag>
//
// cut writes a section that lists the issues closed by the pull requests
// merged since the previous tag. A release heading stops cut when no pull
// requests merged since the previous tag or when the tag fails to follow the
// previous tag.
// notes prints a section's body, which the
// release workflow publishes as the release notes.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
)

const changelogPath = "CHANGELOG.md"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	usage := "usage: changelog cut <heading> [<ref>] | changelog notes <tag>"
	if len(args) == 0 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	var err error
	switch {
	case args[0] == "cut" && (len(args) == 2 || len(args) == 3):
		ref := "HEAD"
		if len(args) == 3 {
			ref = args[2]
		}
		err = cut(args[1], ref)
	case args[0] == "notes" && len(args) == 2:
		err = notes(args[1], stdout)
	default:
		fmt.Fprintln(stderr, usage)
		return 2
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

func cut(heading, ref string) error {
	logRange := ref
	// Without a previous tag, git describe fails and the range starts at
	// the root commit.
	prev, err := git("describe", "--tags", "--abbrev=0", "--exclude", heading, ref)
	prev = strings.TrimSpace(prev)
	first := err != nil
	if !first {
		logRange = prev + ".." + ref
	}
	release := !first && heading != "Unreleased"
	if release {
		if err := nextVersion(prev, heading); err != nil {
			return err
		}
	}
	out, err := git("log", "--format=%s", logRange)
	if err != nil {
		return err
	}
	prs := prNumbers(strings.Split(out, "\n"))
	if release && len(prs) == 0 {
		return fmt.Errorf("no pull requests merged since %s", prev)
	}
	repoURL, issues, err := fetchClosingIssues(prs)
	if err != nil {
		return err
	}
	if first {
		issues = featuresOnly(issues)
	}
	old, err := readChangelog()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	updated := insertSection(old, renderSection(heading, repoURL, issues))
	return os.WriteFile(changelogPath, []byte(updated), 0o644)
}

var versionTag = regexp.MustCompile(`^v(\d+)\.(\d+)\.(\d+)(?:-(alpha|beta|rc))?$`)

// preRank orders pre-release suffixes. A release without a suffix ranks
// above every pre-release of the same version.
var preRank = map[string]int{"alpha": 0, "beta": 1, "rc": 2, "": 3}

type version struct {
	core [3]int
	pre  string
}

func parseVersion(tag string) (version, bool) {
	m := versionTag.FindStringSubmatch(tag)
	if m == nil {
		return version{}, false
	}
	var v version
	for i := range v.core {
		fmt.Sscan(m[i+1], &v.core[i])
	}
	v.pre = m[4]
	return v, true
}

// nextVersion accepts tag when it follows prev without skipping a version.
func nextVersion(prev, tag string) error {
	for _, s := range []string{prev, tag} {
		if !versionTag.MatchString(s) {
			return fmt.Errorf("%s lacks the form v<major>.<minor>.<patch>[-alpha|-beta|-rc]", s)
		}
	}
	p, _ := parseVersion(prev)
	t, _ := parseVersion(tag)
	if tag == prev {
		return fmt.Errorf("%s repeats the previous tag", tag)
	}
	if before(t, p) {
		return fmt.Errorf("%s comes before %s", tag, prev)
	}
	if t.core == p.core {
		return nil
	}
	bumps := [][3]int{
		{p.core[0], p.core[1], p.core[2] + 1},
		{p.core[0], p.core[1] + 1, 0},
		{p.core[0] + 1, 0, 0},
	}
	for _, b := range bumps {
		if t.core == b {
			return nil
		}
	}
	return fmt.Errorf("%s skips a version after %s", tag, prev)
}

func before(a, b version) bool {
	for i := range a.core {
		if a.core[i] != b.core[i] {
			return a.core[i] < b.core[i]
		}
	}
	return preRank[a.pre] < preRank[b.pre]
}

func notes(tag string, stdout io.Writer) error {
	text, err := readChangelog()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	body, err := extractNotes(text, tag)
	if err != nil {
		return err
	}
	_, err = io.WriteString(stdout, body)
	return err
}

func readChangelog() (string, error) {
	b, err := os.ReadFile(changelogPath)
	return strings.ReplaceAll(string(b), "\r\n", "\n"), err
}

func git(args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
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
		fmt.Sscan(m[1], &n)
		numbers = append(numbers, n)
	}
	return numbers
}

type issue struct {
	Number int
	Title  string
	Labels []string
}

// fetchClosingIssues asks GitHub for the repository's URL and the issues the
// pull requests close. Tests replace it.
var fetchClosingIssues = func(prs []int) (string, []issue, error) {
	var fields strings.Builder
	for _, n := range prs {
		fmt.Fprintf(&fields, " p%d: pullRequest(number: %d) { closingIssuesReferences(first: 50) { nodes { number title labels(first: 20) { nodes { name } } } } }", n, n)
	}
	query := `query($owner: String!, $name: String!) { repository(owner: $owner, name: $name) { url` + fields.String() + ` } }`
	cmd := exec.Command("gh", "api", "graphql", "-F", "owner={owner}", "-F", "name={repo}", "-f", "query="+query)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if errors.Is(err, exec.ErrNotFound) {
		return "", nil, errors.New("gh is not installed or not on PATH")
	}
	if err != nil {
		return "", nil, fmt.Errorf("gh api graphql: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return parseClosingIssues(out)
}

func parseClosingIssues(out []byte) (string, []issue, error) {
	type labelNodes struct {
		Nodes []struct {
			Name string `json:"name"`
		} `json:"nodes"`
	}
	type pullRequest struct {
		ClosingIssuesReferences struct {
			Nodes []struct {
				Number int        `json:"number"`
				Title  string     `json:"title"`
				Labels labelNodes `json:"labels"`
			} `json:"nodes"`
		} `json:"closingIssuesReferences"`
	}
	var resp struct {
		Data struct {
			Repository map[string]json.RawMessage `json:"repository"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return "", nil, fmt.Errorf("reading the gh api graphql output: %v", err)
	}
	repo := resp.Data.Repository
	var repoURL string
	if raw, ok := repo["url"]; !ok || json.Unmarshal(raw, &repoURL) != nil || repoURL == "" {
		return "", nil, errors.New("the gh api graphql output names no repository")
	}
	keys := make([]string, 0, len(repo))
	for k := range repo {
		if k != "url" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var issues []issue
	for _, k := range keys {
		var pr *pullRequest
		if err := json.Unmarshal(repo[k], &pr); err != nil {
			return "", nil, fmt.Errorf("reading pull request %s: %v", strings.TrimPrefix(k, "p"), err)
		}
		if pr == nil {
			continue
		}
		for _, n := range pr.ClosingIssuesReferences.Nodes {
			is := issue{Number: n.Number, Title: n.Title}
			for _, l := range n.Labels.Nodes {
				is.Labels = append(is.Labels, l.Name)
			}
			issues = append(issues, is)
		}
	}
	return repoURL, issues, nil
}

// groups maps labels to headings, in the order the headings appear.
var groups = []struct{ label, heading string }{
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

// featuresOnly keeps the issues grouped under Features. A first release
// lists only features, because its fixes repair code that was never released.
func featuresOnly(issues []issue) []issue {
	var kept []issue
	for _, is := range issues {
		if groupOf(is) == "Features" {
			kept = append(kept, is)
		}
	}
	return kept
}

// command matches bot-sessions and its subcommands as a whole word. The
// subcommands copy the commands registered in the root package's main.go,
// plus launch, which older issue titles name.
var command = regexp.MustCompile(`(^|[^\w./-])(bot-sessions(?: (?:add-ci|add-hook|check|doctor|end|guard|init|interrupt|launch|prune|review-gate|sessions|session|start|status|sync)\b)?)($|[^\w./-])`)

// codeSpans wraps the commands in an issue's title in backticks. Text that
// is already in a code span stays as it is.
func codeSpans(title string) string {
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
			fmt.Fprintf(&b, "- %s ([#%d](%s/issues/%d)).\n", codeSpans(is.Title), is.Number, strings.TrimSuffix(repoURL, "/"), is.Number)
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

// insertSection replaces the section with the same heading, or else the
// Unreleased section, or else adds the section above the newest release.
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
	if at < 0 {
		for i, s := range sections {
			if s.heading == "Unreleased" {
				at = i
				break
			}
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
	return "", fmt.Errorf("%s lacks a section for %s", changelogPath, tag)
}
