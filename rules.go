package main

import (
	"embed"
	"slices"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/gitremote"
)

//go:embed rules/*.md
var ruleTopicFiles embed.FS

// ruleTopics lists the topics of the shared rules in the order sessions
// receive them. Each topic is one file under rules/ and one SessionStart
// hook, because Claude Code shows a hook's output over 10,000 characters
// only as a preview. The order lives here, so a topic file's size has no
// bearing on the other files.
var ruleTopics = []string{
	"shared-rules",
	"writing-style",
	"what-a-person-reads",
	"issue-plan-execute",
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

// unknownRepo fills {upstreamRepo} when the upstream remote's URL names no
// GitHub repository. It reads as a value for the agent to fill in, as <path>
// does. gh would reject {owner}/{repo} in --repo.
const unknownRepo = "<owner>/<repo>"

// rulesParamsFor reads the placeholder values for the repository at root.
// BaseBranch is base when <remote>/HEAD is unset, which is common: a remote
// added by hand and many CI checkouts lack it.
func rulesParamsFor(root, base string) rulesParams {
	upstream := upstreamRemote(root)
	repo := gitremote.Repo(root, upstream)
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
	ref, err := gitOutput(dir, "symbolic-ref", "-q", "--short", "refs/remotes/"+remote+"/HEAD")
	if err != nil {
		return "", false
	}
	return strings.TrimPrefix(ref, remote+"/"), true
}

// placeholders lists the names that renderRules fills.
var placeholders = []string{"pushRemote", "upstreamRemote", "baseBranch", "upstreamRepo"}

// renderRules fills the placeholders.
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
