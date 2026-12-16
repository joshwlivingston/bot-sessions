package prdraft

import "testing"

func TestParse(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		text, title, body, err string
	}{
		{"fix: x\n\nBody.\n", "fix: x", "Body.", ""},
		{"fix: x\r\n\r\nBody.\r\nMore.  \r\n", "fix: x", "Body.\nMore.", ""},
		{"fix: x\n\n", "fix: x", "", ""},
		{"\n\nBody.\n", "", "", "the first line, which holds the title, is empty"},
		{"fix: x\nBody.\n", "", "", "a blank line must follow the title"},
		{"fix: x", "", "", "a blank line must follow the title"},
	} {
		title, body, err := Parse([]byte(tc.text))
		gotErr := ""
		if err != nil {
			gotErr = err.Error()
		}
		if title != tc.title || body != tc.body || gotErr != tc.err {
			t.Errorf("Parse(%q) = %q, %q, %q, want %q, %q, %q", tc.text, title, body, gotErr, tc.title, tc.body, tc.err)
		}
	}
}
