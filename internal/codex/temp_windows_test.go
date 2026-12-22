package codex

import (
	"path/filepath"
	"testing"
)

func TestCanGrant(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if !canGrant(dir) {
		t.Errorf("canGrant(%q) = false, want true", dir)
	}
	missing := filepath.Join(dir, "missing")
	if canGrant(missing) {
		t.Errorf("canGrant(%q) = true, want false", missing)
	}
}
