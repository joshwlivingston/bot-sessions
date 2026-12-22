package words

import (
	"slices"
	"testing"
)

func TestSplit(t *testing.T) {
	t.Parallel()
	tests := []struct {
		value string
		want  []string
	}{
		{"--model opus", []string{"--model", "opus"}},
		{"  --model\topus  ", []string{"--model", "opus"}},
		{`--append-system-prompt 'be "brief"'`, []string{"--append-system-prompt", `be "brief"`}},
		{`--append-system-prompt "say \"hi\" \\ bye"`, []string{"--append-system-prompt", `say "hi" \ bye`}},
		{`--add-dir C:\work "C:\My work"`, []string{"--add-dir", `C:\work`, `C:\My work`}},
		{`--x '' a"b c"d`, []string{"--x", "", "ab cd"}},
		{"", nil},
	}
	for _, tt := range tests {
		got, err := Split("--agent-args", tt.value)
		if err != nil || !slices.Equal(got, tt.want) {
			t.Errorf("Split(%q) = %q, %v, want %q", tt.value, got, err, tt.want)
		}
	}
	for value, want := range map[string]string{
		"--model 'opus": "--agent-args has an unclosed ' quote",
		`--model "opus`: `--agent-args has an unclosed " quote`,
		`--model "op\"`: `--agent-args has an unclosed " quote`,
	} {
		if got, err := Split("--agent-args", value); err == nil || err.Error() != want {
			t.Errorf("Split(%q) = %q, %v, want error %q", value, got, err, want)
		}
	}
}
