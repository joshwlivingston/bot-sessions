// Package planform reads the plan form that a plan session writes to
// plans/N.json, and renders it as the Markdown draft that the maintainer
// approves. A draft counts only when it is the form's rendering, so every
// plan has the same shape whichever agent wrote it.
package planform

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// Form is a plan: the branch it builds on and its ordered steps.
type Form struct {
	Branch string `json:"branch"`
	Steps  []Step `json:"steps"`
}

// Step is one logical unit of a plan, with one commit.
type Step struct {
	Title  string   `json:"title"`
	Do     []string `json:"do"`
	Verify []string `json:"verify"`
}

// Load reads and validates the form at path. A read error is an
// *fs.PathError. Otherwise each problem names the field to fix, and the
// error lists every problem, one per line.
func Load(path string) (Form, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Form{}, err
	}
	var f Form
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return Form{}, err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return Form{}, errors.New("write one JSON object")
	}
	return f, f.validate()
}

func (f Form) validate() error {
	var problems []error
	line := func(field, s string) {
		if strings.TrimSpace(s) == "" || strings.ContainsAny(s, "\r\n") {
			problems = append(problems, fmt.Errorf("%s: write one line", field))
		}
	}
	bullets := func(field string, items []string) {
		if len(items) == 0 {
			problems = append(problems, fmt.Errorf("%s: add at least one bullet", field))
		}
		for i, s := range items {
			line(fmt.Sprintf("%s[%d]", field, i), s)
		}
	}
	line("branch", f.Branch)
	if len(f.Steps) == 0 {
		problems = append(problems, errors.New("steps: add at least one step"))
	}
	for i, s := range f.Steps {
		field := fmt.Sprintf("steps[%d]", i)
		line(field+".title", s.Title)
		bullets(field+".do", s.Do)
		bullets(field+".verify", s.Verify)
	}
	return errors.Join(problems...)
}

// Render is issue n's plan draft in Markdown, from a form that Load
// accepted.
func Render(n int, f Form) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "# Plan for #%d\n\nBranch: `%s`\n", n, strings.TrimSpace(f.Branch))
	list := func(label string, items []string) {
		fmt.Fprintf(&b, "\n%s\n\n", label)
		for _, s := range items {
			fmt.Fprintf(&b, "- %s\n", strings.TrimSpace(s))
		}
	}
	for i, s := range f.Steps {
		fmt.Fprintf(&b, "\n## %d. %s\n", i+1, strings.TrimSpace(s.Title))
		list("Do:", s.Do)
		list("Verify:", s.Verify)
	}
	return []byte(b.String())
}
