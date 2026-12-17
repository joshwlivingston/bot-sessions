// Command changelog builds and prints the sections of CHANGELOG.md with
// package changelog.
//
//	go run ./internal/cmd/changelog cut <heading> [<ref>]
//	go run ./internal/cmd/changelog notes <tag>
package main

import (
	"fmt"
	"os"

	"github.com/joshwlivingston/bot-sessions/internal/changelog"
	"github.com/joshwlivingston/bot-sessions/internal/gh"
)

func main() {
	usage := "usage: changelog cut <heading> [<ref>] | changelog notes <tag>"
	args := os.Args[1:]
	var err error
	switch {
	case len(args) > 0 && args[0] == "cut" && (len(args) == 2 || len(args) == 3):
		ref := "HEAD"
		if len(args) == 3 {
			ref = args[2]
		}
		fetch := func(prs []int) (string, []gh.ClosedIssue, error) { return (gh.GH{}).ClosingIssues("", "", prs) }
		err = changelog.Cut(".", fetch, args[1], ref)
	case len(args) == 2 && args[0] == "notes":
		var body string
		if body, err = changelog.Notes(".", args[1]); err == nil {
			_, err = os.Stdout.WriteString(body)
		}
	default:
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
