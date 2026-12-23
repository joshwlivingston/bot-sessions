package agent

import (
	"errors"
	"slices"
	"testing"
)

func TestAccessError(t *testing.T) {
	t.Parallel()
	err := error(&AccessError{Cause: "Codex runs an untrusted project read-only.", File: "/home/a/.codex/config.toml", Fix: "Add these lines:\n  [windows]\n  sandbox = \"elevated\"", Output: "denied"})
	want := "the session can't save its drafts\n" +
		"  Cause:  Codex runs an untrusted project read-only.\n" +
		"  File:   /home/a/.codex/config.toml\n" +
		"  Fix:    Add these lines:\n" +
		"            [windows]\n" +
		"            sandbox = \"elevated\"\n" +
		"  Output: denied"
	if got := err.Error(); got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
	if !errors.Is(err, ErrAccess) {
		t.Errorf("errors.Is(err, ErrAccess) = false")
	}
	if got := (&AccessError{Cause: "c"}).Error(); got != "the session can't save its drafts\n  Cause:  c" {
		t.Errorf("without File and Fix: %q", got)
	}
	if got := (&AccessError{Cause: "c"}).Details(); got != nil {
		t.Errorf("Details() without File, Fix and Output = %q", got)
	}
}

func TestAccessErrorDetails(t *testing.T) {
	t.Parallel()
	e := &AccessError{Cause: "c", File: "/home/a/.codex/config.toml", Fix: "Add these lines:\n  [windows]", Output: "denied"}
	want := []string{
		"File:   /home/a/.codex/config.toml",
		"Fix:    Add these lines:\n          [windows]",
		"Output: denied",
	}
	if got := e.Details(); !slices.Equal(got, want) {
		t.Errorf("Details() = %q, want %q", got, want)
	}
}
