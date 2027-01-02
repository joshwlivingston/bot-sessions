package codex

import "testing"

func TestPermissionKeys(t *testing.T) {
	const menu = `Would you like to run this command?
    1. Yes, proceed (y)
  › 2. No, continue without
       running it (esc)
 Press enter to confirm or
 esc to cancel`
	const form = `Command: bot-sessions submit 12
 Type approve SAMPLE to run this command once.
 Type approve SAMPLE
 ›
 enter to submit · esc to cancel`
	for _, tc := range []struct{ screen, keys string }{
		{menu, "12\x1b"},
		{form, "\x1b"},
		{form + "\nAnother question?\n› Type your answer\nenter to submit · esc to cancel", ""},
		{"Type approve\nSAMPLE\n› Type your answer\nenter to submit · esc to cancel", "\x1b"},
		{form + "\n› Write a change", ""},
		{menu + "\nDone.", ""},
		{"› 1. Red\n2. Blue\nPress enter to confirm or esc to cancel", ""},
		{"1. Yes\n2. No\nPress enter to confirm or esc to cancel", ""},
		{"A question\nenter to submit · esc to cancel", ""},
		{"Another question?\n› Type approve SAMPLE\nenter to submit · esc to cancel", ""},
	} {
		if got := PermissionKeys(tc.screen); got != tc.keys {
			t.Errorf("%q: keys %q, want %q", tc.screen, got, tc.keys)
		}
	}
}
