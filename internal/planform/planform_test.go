package planform

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite testdata/*.golden")

func load(t *testing.T, form string) (Form, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "1.json")
	if err := os.WriteFile(path, []byte(form), 0o644); err != nil {
		t.Fatal(err)
	}
	return Load(path)
}

const valid = `{
  "branch": "feat/csv-export",
  "steps": [
    {"title": "Add the CSV writer", "do": ["Add writeCSV in export.go.", "Quote each field."], "verify": ["go vet ./..."]},
    {"title": "Add the export flag", "do": ["Add --csv to export."], "verify": ["Run export --csv on a sample."]}
  ]
}`

func TestLoad(t *testing.T) {
	cases := []struct{ name, form, want string }{
		{"no branch", `{"steps": [{"title": "t", "do": ["d"], "verify": ["v"]}]}`, "branch: write one line"},
		{"two-line branch", `{"branch": "a\nb", "steps": [{"title": "t", "do": ["d"], "verify": ["v"]}]}`, "branch: write one line"},
		{"no steps", `{"branch": "b"}`, "steps: add at least one step"},
		{"blank title", `{"branch": "b", "steps": [{"title": " ", "do": ["d"], "verify": ["v"]}]}`, "steps[0].title: write one line"},
		{"no verify", `{"branch": "b", "steps": [{"title": "t", "do": ["d"], "verify": ["v"]}, {"title": "t", "do": ["d"]}]}`, "steps[1].verify: add at least one bullet"},
		{"two-line bullet", `{"branch": "b", "steps": [{"title": "t", "do": ["d", "e", "f\ng"], "verify": ["v"]}]}`, "steps[0].do[2]: write one line"},
		{"every problem", `{"branch": "", "steps": [{"title": "t", "do": [], "verify": [""]}]}`, "branch: write one line\nsteps[0].do: add at least one bullet\nsteps[0].verify[0]: write one line"},
		{"unknown field", `{"branch": "b", "steps": [{"title": "t", "do": ["d"], "verify": ["v"], "notes": "n"}]}`, `json: unknown field "notes"`},
		{"two objects", valid + "{}", "write one JSON object"},
	}
	for _, c := range cases {
		_, err := load(t, c.form)
		if err == nil {
			t.Errorf("%s: Load = nil, want %q", c.name, c.want)
			continue
		}
		got := err.Error()
		if c.name == "unknown field" || c.name == "two objects" {
			// The message starts with the temporary path.
			if !strings.HasSuffix(got, c.want) {
				t.Errorf("%s: Load = %q, want a suffix %q", c.name, got, c.want)
			}
			continue
		}
		if got != c.want {
			t.Errorf("%s: Load = %q, want %q", c.name, got, c.want)
		}
	}
	if _, err := load(t, valid); err != nil {
		t.Errorf("valid form: Load = %v", err)
	}
}

func TestRender(t *testing.T) {
	f, err := load(t, valid)
	if err != nil {
		t.Fatal(err)
	}
	got := Render(42, f)
	path := filepath.Join("testdata", "render.golden")
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Errorf("Render mismatch\n--- got\n%s\n--- want\n%s", got, want)
	}
}
