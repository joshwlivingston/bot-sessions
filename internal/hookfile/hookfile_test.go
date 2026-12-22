package hookfile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMerge(t *testing.T) {
	t.Parallel()
	owned := func(h map[string]any) bool { c, _ := h["command"].(string); return strings.HasSuffix(c, " approval") }
	approval := map[string]any{"type": "command", "command": "new approval"}
	events := map[string][]any{"PreToolUse": []any{map[string]any{"matcher": "Bash", "hooks": []any{approval}}}}
	old := `{"hooks": {"PreToolUse": [{"matcher": "Bash", "hooks": [
		{"type": "command", "command": "lint"},
		{"type": "command", "command": "old approval"}
	]}]}}`
	got, changed, err := Merge("settings.json", []byte(old), events, owned)
	if err != nil || !changed {
		t.Fatalf("Merge = changed %v, error %v, want a change", changed, err)
	}
	want := `{"hooks": {"PreToolUse": [
		{"matcher": "Bash", "hooks": [{"type": "command", "command": "lint"}]},
		{"matcher": "Bash", "hooks": [{"type": "command", "command": "new approval"}]}
	]}}`
	if !SameJSON(got, []byte(want)) {
		t.Errorf("settings =\n%s\nwant\n%s", got, want)
	}
	if again, changed, err := Merge("settings.json", got, events, owned); err != nil || changed || string(again) != string(got) {
		t.Errorf("second merge = changed %v, error %v, want the file as it was", changed, err)
	}
	_, _, err = Merge("settings.json", []byte(`{"hooks": {"PreToolUse": {}}}`), events, owned)
	if want := "settings.json: hooks.PreToolUse is map[string]interface {} instead of a list"; err == nil || err.Error() != want {
		t.Errorf("error = %v, want %q", err, want)
	}
}

func TestHasOwned(t *testing.T) {
	t.Parallel()
	owned := func(h map[string]any) bool { c, _ := h["command"].(string); return strings.Contains(c, "mine") }
	dir := t.TempDir()
	for _, tc := range []struct {
		name, text string
		want       bool
	}{
		{"owned", `{"hooks": {"Stop": [{"hooks": [{"command": "mine"}]}]}}`, true},
		{"other", `{"hooks": {"Stop": [{"hooks": [{"command": "theirs"}]}]}}`, false},
		{"broken and owned", `{"hooks": mine`, true},
		{"broken", `{"hooks": `, false},
	} {
		path := filepath.Join(dir, tc.name+".json")
		if err := os.WriteFile(path, []byte(tc.text), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := HasOwned(path, owned); got != tc.want {
			t.Errorf("%s: HasOwned = %v, want %v", tc.name, got, tc.want)
		}
	}
	if HasOwned(filepath.Join(dir, "missing.json"), owned) {
		t.Error("missing file: HasOwned = true, want false")
	}
}
