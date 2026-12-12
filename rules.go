package main

import (
	"embed"
	"fmt"
	"path"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/gitremote"
)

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

// normalizeRules normalizes line endings so a Windows checkout of the rules
// prints the same bytes as any other checkout.
func normalizeRules(rules string) string {
	return strings.TrimRight(strings.ReplaceAll(rules, "\r\n", "\n"), "\n")
}
