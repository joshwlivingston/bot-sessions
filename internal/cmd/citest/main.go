// Command citest picks the commit that the scheduled test workflow tests and
// lists the changes behind a red run.
//
//	go run ./internal/cmd/citest pick < runs.txt
//	go run ./internal/cmd/citest changes <sha> < runs.txt
//
// Both read earlier scheduled and manual runs on stdin, one finished run per
// line, newest first: "<sha> <conclusion>". The list comes from the CI host's
// API, such as gh run list on GitHub.
//
// pick prints "sha=<HEAD>" and "run=true" or "run=false" as key=value lines.
// run is false when HEAD already has a result.
//
// changes prints each first-parent commit since the newest earlier commit
// whose result is success, then the pull requests those commits merged.
package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
)

func main() {
	os.Exit(run(".", os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

// run runs the command in the repository at dir.
func run(dir string, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	usage := "usage: citest pick | citest changes <sha>"
	var err error
	switch {
	case len(args) == 1 && args[0] == "pick":
		err = pick(dir, results(stdin), stdout)
	case len(args) == 2 && args[0] == "changes":
		err = changes(dir, args[1], results(stdin), stdout)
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

// results maps each commit to its oldest success or failure run. That run
// tested the commit or failed while picking it. The workflow cancels each run
// that skips the tests, and a cancelled run leaves the commit without a result.
func results(runs io.Reader) map[string]string {
	result := map[string]string{}
	scanner := bufio.NewScanner(runs)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) != 2 {
			continue
		}
		sha, conclusion := fields[0], fields[1]
		// GitLab names a failed pipeline "failed".
		if conclusion == "failed" {
			conclusion = "failure"
		}
		if conclusion == "success" || conclusion == "failure" {
			// Input is newest first, so the last write is the oldest run.
			result[sha] = conclusion
		}
	}
	return result
}

func pick(dir string, result map[string]string, stdout io.Writer) error {
	out, err := git(dir, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	sha := strings.TrimSpace(out)
	_, tested := result[sha]
	fmt.Fprintf(stdout, "sha=%s\nrun=%t\n", sha, !tested)
	return nil
}

var prSuffix = regexp.MustCompile(`\(#(\d+)\)$`)

func changes(dir, sha string, result map[string]string, stdout io.Writer) error {
	out, err := git(dir, "log", "--first-parent", "--format=%H %h %s", sha)
	if err != nil {
		return err
	}
	var commits, prs []string
	green := false
	for i, line := range strings.Split(strings.TrimSpace(out), "\n") {
		full, rest, _ := strings.Cut(line, " ")
		if i > 0 && result[full] == "success" {
			green = true
			break
		}
		commits = append(commits, rest)
		if m := prSuffix.FindStringSubmatch(rest); m != nil {
			prs = append(prs, "#"+m[1])
		}
	}
	if !green {
		short, _, _ := strings.Cut(commits[0], " ")
		fmt.Fprintf(stdout, "No earlier commit passed the scheduled tests.\n\nCommits:\n%s\n", short)
		return nil
	}
	fmt.Fprintln(stdout, "Commits since the last green run:")
	for _, c := range commits {
		fmt.Fprintln(stdout, c)
	}
	fmt.Fprintln(stdout, "\nPull requests:")
	for _, pr := range prs {
		fmt.Fprintln(stdout, pr)
	}
	return nil
}

func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}
