package claude

import "testing"

func TestPermissionKeys(t *testing.T) {
	const prompt = `Do you want to proceed?
 ❯ 1. Yes
   2. Yes, and allow this
      command for this session
   3. No

 Esc to cancel · Tab to amend`
	for _, tc := range []struct{ screen, keys string }{
		{prompt, "123\x1b"},
		{"  1. Yes\n❯ 2. No\nEsc to cancel\n  ", "12\x1b"},
		{prompt + "\nDone.\n❯ ", ""},
		{"❯ 1. Plan\n  2. Build\nEsc to cancel", ""},
		{"1. Yes\n2. No\nEsc to cancel", ""},
		{"❯ 1. Yesterday\n2. Now\nEsc to cancel", ""},
	} {
		if got := PermissionKeys(tc.screen); got != tc.keys {
			t.Errorf("%q: keys %q, want %q", tc.screen, got, tc.keys)
		}
	}
}
