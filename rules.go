package main

import (
	"crypto/sha256"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/git"
)

//go:embed rules/*.md
var ruleTopicFiles embed.FS

// ruleTopics lists the shared rules' topics in the order sessions
// receive them. Each topic is one file under rules/ and one SessionStart
// hook, because Claude Code shows a hook's output over 10,000 characters
// only as a preview. This list sets the order, so a topic file's size
// leaves the other files unaffected.
var ruleTopics = []string{
	"shared-rules",
	"writing-style",
	"what-a-person-reads",
	"issue-plan-build",
	"who-does-what",
	"issues-plans-prs-commits",
	"branch-review",
	"incidental-findings",
	"checklists",
	"tests",
}

// ruleTopic returns one topic's text, before rendering. It reports false
// for a name missing from ruleTopics.
func ruleTopic(name string) (string, bool) {
	if !slices.Contains(ruleTopics, name) {
		return "", false
	}
	data, err := ruleTopicFiles.ReadFile("rules/" + name + ".md")
	if err != nil {
		panic(err)
	}
	return string(data), true
}

// allRules joins every topic in order, before rendering.
func allRules() string {
	var topics []string
	for _, name := range ruleTopics {
		text, _ := ruleTopic(name)
		topics = append(topics, text)
	}
	return strings.Join(topics, "\n")
}

// rulesParams holds the values that fill the shared rules' placeholders.
type rulesParams struct {
	PushRemote     string
	UpstreamRemote string
	BaseBranch     string
	// UpstreamRepo is the upstream repository's owner/name.
	UpstreamRepo string
}

// unknownRepo fills {upstreamRepo} when the upstream remote's URL fails to
// name a GitHub repository. It reads as a value for the agent to fill in,
// as <path> does. gh would reject {owner}/{repo} in --repo.
const unknownRepo = "<owner>/<repo>"

// rulesParamsFor reads the placeholder values for the repository at root.
// BaseBranch is base when <remote>/HEAD is unset, which is common: a remote
// added by hand and many CI checkouts lack it.
func rulesParamsFor(root, base string) rulesParams {
	upstream := upstreamRemote(root)
	repo := git.RemoteRepo(root, upstream)
	if repo == "" {
		repo = unknownRepo
	}
	if b, ok := remoteDefaultBranch(root, upstream); ok {
		base = b
	}
	return rulesParams{
		PushRemote:     pushRemote(root),
		UpstreamRemote: upstream,
		BaseBranch:     base,
		UpstreamRepo:   repo,
	}
}

// remoteDefaultBranch is remote's default branch. It reports false when
// <remote>/HEAD is unset.
func remoteDefaultBranch(dir, remote string) (string, bool) {
	ref, err := git.Output(dir, "symbolic-ref", "-q", "--short", "refs/remotes/"+remote+"/HEAD")
	if err != nil {
		return "", false
	}
	return strings.TrimPrefix(ref, remote+"/"), true
}

// placeholders lists the names that renderRules fills.
var placeholders = []string{"pushRemote", "upstreamRemote", "baseBranch", "upstreamRepo"}

func renderRules(rules string, p rulesParams) string {
	return strings.NewReplacer(
		"{pushRemote}", p.PushRemote,
		"{upstreamRemote}", p.UpstreamRemote,
		"{baseBranch}", p.BaseBranch,
		"{upstreamRepo}", p.UpstreamRepo,
	).Replace(rules)
}

// normalizeRules normalizes line endings so a Windows checkout of the rules
// prints the same bytes as any other checkout.
func normalizeRules(rules string) string {
	return strings.TrimRight(strings.ReplaceAll(rules, "\r\n", "\n"), "\n")
}

// levelNames lists the levels from the one that wins to the one that loses.
var levelNames = []string{"repo", "user", "machine"}

// ruleLevel is one place that can override built-in topics and add topics
// of its own. Its folder holds override/<topic>.md and added/<name>.md.
type ruleLevel struct {
	name string
	dir  string
}

// userRulesDir is the user level's folder. Tests replace it.
var userRulesDir = func() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "bot-sessions", "rules"), nil
}

// machineRulesDir is the machine level's folder. Tests replace it.
var machineRulesDir = func() string {
	if runtime.GOOS == "windows" {
		// An empty ProgramData would make the path relative to the
		// working folder.
		base := os.Getenv("ProgramData")
		if base == "" {
			base = `C:\ProgramData`
		}
		return filepath.Join(base, "bot-sessions", "rules")
	}
	return "/etc/bot-sessions/rules"
}

// ruleLevels returns the levels for the repository at root, from the one
// that wins to the one that loses. A user whose config folder is unknown
// lacks a user level.
func ruleLevels(root string) []ruleLevel {
	levels := []ruleLevel{{"repo", filepath.Join(filepath.FromSlash(root), ".bot-sessions", "rules")}}
	if dir, err := userRulesDir(); err == nil {
		levels = append(levels, ruleLevel{"user", dir})
	}
	return append(levels, ruleLevel{"machine", machineRulesDir()})
}

// builtInLevel names the source of a topic without an override at any level.
const builtInLevel = "default"

// ruleSource names where a topic's text comes from: a level and its file,
// or builtInLevel without a file.
type ruleSource struct {
	level string
	path  string
}

// resolveTopic returns topic's text before rendering, from the first level
// whose override folder holds the topic, or else the built-in default. It
// only reads files. A missing file or folder counts as a missing override.
func resolveTopic(root, topic string) (string, ruleSource, error) {
	for _, l := range ruleLevels(root) {
		path := filepath.Join(l.dir, "override", topic+".md")
		data, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", ruleSource{}, err
		}
		return stripExportHeader(withoutBOM(data)), ruleSource{l.name, path}, nil
	}
	text, _ := ruleTopic(topic)
	return text, ruleSource{level: builtInLevel}, nil
}

// exportHeader is the first line that rules export writes. The hash covers
// the built-in topic after normalizeRules, so a person can tell whether the
// built-in topic changed since the export.
func exportHeader(topic string) string {
	text, _ := ruleTopic(topic)
	return fmt.Sprintf("<!-- bot-sessions rules export: %s sha256:%x -->", topic, sha256.Sum256([]byte(normalizeRules(text))))
}

// exportHeaderLine matches an export header at the start of text, with
// its line ending.
var exportHeaderLine = regexp.MustCompile(`\A<!-- bot-sessions rules export: [\w.-]+ sha256:[0-9a-f]{64} -->(\r?\n|\z)`)

// stripExportHeader removes the export header from text's first line.
func stripExportHeader(text string) string {
	return exportHeaderLine.ReplaceAllString(text, "")
}

// addedSlots is the number of added topics that load. opt-in commits one
// SessionStart hook per slot, so adding or removing a topic changes only
// what a slot prints. Each topic keeps its own hook, which keeps each under
// Claude Code's preview limit.
const addedSlots = 10

// addedTopic is one file in a level's added folder.
type addedTopic struct {
	name string
	text string
	ruleSource
}

// addedTopicFiles returns the added topics for the repository at root,
// sorted by name. A topic at a higher level replaces one with the same name
// at a lower level. Topics that hold only white space stay in the list.
func addedTopicFiles(root string) ([]addedTopic, error) {
	byName := map[string]addedTopic{}
	for _, l := range ruleLevels(root) {
		dir := filepath.Join(l.dir, "added")
		entries, err := os.ReadDir(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			name, ok := strings.CutSuffix(e.Name(), ".md")
			if !ok || e.IsDir() {
				continue
			}
			if _, found := byName[name]; found {
				continue
			}
			path := filepath.Join(dir, e.Name())
			data, err := os.ReadFile(path)
			if err != nil {
				return nil, err
			}
			byName[name] = addedTopic{name, withoutBOM(data), ruleSource{l.name, path}}
		}
	}
	topics := make([]addedTopic, 0, len(byName))
	for _, name := range slices.Sorted(maps.Keys(byName)) {
		topics = append(topics, byName[name])
	}
	return topics, nil
}

// withoutBOM returns data as text without a leading UTF-8 byte order mark,
// which some Windows editors write. A file that holds only the mark still
// turns its topic off.
func withoutBOM(data []byte) string {
	return strings.TrimPrefix(string(data), string(rune(0xFEFF)))
}

// isOff reports whether text turns its topic off, as a blank file does.
func isOff(text string) bool {
	return strings.TrimSpace(text) == ""
}

// addedTopics returns the added topics that load, in slot order.
func addedTopics(root string) ([]addedTopic, error) {
	files, err := addedTopicFiles(root)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(files, func(a addedTopic) bool { return isOff(a.text) }), nil
}
