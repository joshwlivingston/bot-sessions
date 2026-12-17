// Package prdraft reads the pull request draft that issue N's build session
// writes and its review session updates. bot-sessions submit sends the draft, and the approval hook shows
// it, and the hook can't import package main.
package prdraft

import (
	"errors"
	"strconv"
	"strings"
)

// Dir is the folder that holds the drafts, relative to the main worktree.
const Dir = "plans"

// Path is issue n's draft, relative to the main worktree.
func Path(n int) string {
	return Dir + "/" + strconv.Itoa(n) + ".pr.md"
}

// Parse reads a draft: the title on the first line, a blank line, then the
// body. The body ends without white space.
func Parse(data []byte) (title, body string, err error) {
	first, rest, _ := strings.Cut(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	title = strings.TrimSpace(first)
	if title == "" {
		return "", "", errors.New("the first line, which holds the title, is empty")
	}
	blank, body, found := strings.Cut(rest, "\n")
	if !found || strings.TrimSpace(blank) != "" {
		return "", "", errors.New("a blank line must follow the title")
	}
	return title, Normalize(body), nil
}

// Normalize is s with Unix line endings and without trailing white space,
// so that a draft and a pull request's text compare equal when GitHub
// changed only those.
func Normalize(s string) string {
	return strings.TrimRight(strings.ReplaceAll(s, "\r\n", "\n"), " \t\r\n")
}
