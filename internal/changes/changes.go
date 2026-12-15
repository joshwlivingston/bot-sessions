// Package changes lists the commits and pull requests behind a red test run.
package changes

import (
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/git"
)

var prSuffix = regexp.MustCompile(`\(#(\d+)\)$`)

// Since lists each first-parent commit of sha since the newest earlier
// commit whose result is "success", then the pull requests those commits
// merged. A merged pull request is a subject that ends in "(#N)". results
// maps a full commit hash to "success" or "failure". dir is the repository,
// or "" for the current folder.
func Since(dir, sha string, results map[string]string) (string, error) {
	out, err := git.Output(dir, "log", "--first-parent", "--format=%H %h %s", sha)
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return "", fmt.Errorf("git log --first-parent %s: %w: %s", sha, err, strings.TrimSpace(string(exit.Stderr)))
		}
		return "", fmt.Errorf("git log --first-parent %s: %w", sha, err)
	}
	var commits, prs []string
	green := false
	for i, line := range strings.Split(out, "\n") {
		full, rest, _ := strings.Cut(strings.TrimRight(line, "\r"), " ")
		if i > 0 && results[full] == "success" {
			green = true
			break
		}
		commits = append(commits, rest)
		if m := prSuffix.FindStringSubmatch(rest); m != nil {
			prs = append(prs, "#"+m[1])
		}
	}
	var b strings.Builder
	if !green {
		short, _, _ := strings.Cut(commits[0], " ")
		fmt.Fprintf(&b, "No earlier commit passed the tests.\n\nCommits:\n%s\n", short)
		return b.String(), nil
	}
	b.WriteString("Commits since the last green run:\n")
	for _, c := range commits {
		b.WriteString(c + "\n")
	}
	b.WriteString("\nPull requests:\n")
	for _, pr := range prs {
		b.WriteString(pr + "\n")
	}
	return b.String(), nil
}
