package release

import "testing"

func TestBefore(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"v0.2.0-alpha", "v0.2.0-beta", true},
		{"v0.2.0-beta", "v0.2.0-rc", true},
		{"v0.2.0-rc", "v0.2.0", true},
		{"v0.2.0", "v0.2.0-alpha", false},
		{"v0.2.1", "v0.3.0", true},
		{"v0.3.0", "v0.2.9", false},
		{"v1.0.0", "v0.9.9", false},
		{"v0.2.0", "v0.2.0", false},
	} {
		a, okA := Parse(tc.a)
		b, okB := Parse(tc.b)
		if !okA || !okB {
			t.Fatalf("Parse(%q) or Parse(%q) failed", tc.a, tc.b)
		}
		if got := a.Before(b); got != tc.want {
			t.Errorf("%s.Before(%s) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestParse(t *testing.T) {
	t.Parallel()
	v, ok := Parse("v1.2.3-rc")
	if !ok || v != (Version{Core: [3]int{1, 2, 3}, Pre: "rc"}) {
		t.Errorf("Parse(v1.2.3-rc) = %v, %v", v, ok)
	}
	for _, s := range []string{"dev", "1.2.3", "v1.2", "v1.2.3-gamma"} {
		if _, ok := Parse(s); ok {
			t.Errorf("Parse(%q) succeeded, want failure", s)
		}
	}
}
