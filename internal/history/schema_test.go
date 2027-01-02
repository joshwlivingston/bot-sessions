package history

import (
	"strings"
	"testing"
)

const finding = `{"kind":"finding","topic":"orders","input":"A:1 B:2","expected":"B:2","basis":"fixture","entries":[{"method":"Get","path":"orders.go","first":1,"last":1,"observed":"B:1"}]}`
const assumption = `{"kind":"assumption","topic":"orders","claim":"cache","disproof":"disable cache"}`

func TestSchema(t *testing.T) {
	for _, s := range []string{finding, assumption,
		`{"kind":"decision","topic":"a","choice":"x","rationale":"y","reference":"#1"}`,
		`{"kind":"failed_approach","topic":"a","attempt":"x","failure":"y","reference":"log"}`,
		`{"kind":"change","topic":"a","commit":"abc","paths":["a"],"effect":"x","findings":[1]}`,
		`{"kind":"test","topic":"a","check":"x","revision":"abc","outcome":"passed","reference":"log"}`,
	} {
		if _, err := parse([]byte(s), false); err != nil {
			t.Fatal(err)
		}
		for _, bad := range []string{s + "{}", s[:len(s)-1] + `,"summary":"x"}`, s[:len(s)-1] + `,"to\u0070ic":"x"}`, strings.Replace(s, "topic", "input", 1), strings.Replace(s, "topic", "dir", 1)} {
			reject(t, bad)
		}
	}
	for _, pair := range [][2]string{{"observed", "unchecked"}, {`"observed":"B:1"`, `"unchecked":true`}, {"B:1", `x\ny`}, {"B:1", " "}, {"method", "Method"}, {"first", "last"}, {"first", "issue"}, {"1,", "0,"}} {
		reject(t, strings.Replace(finding, pair[0], pair[1], 1))
	}
}

func reject(t *testing.T, s string) {
	t.Helper()
	if _, err := parse([]byte(s), false); err == nil || len(err.Error()) > 160 {
		t.Fatalf("unexpected error %v for %q", err, s)
	}
}

func TestBounds(t *testing.T) {
	for k, n := range map[string]int{"topic": 48, "check": 96, "method": 96, "path": 256, "reference": 256, "claim": 160} {
		if validateText(k, strings.Repeat("x", n)) != nil || validateText(k, strings.Repeat("x", n+1)) == nil {
			t.Fatal(k)
		}
	}
	for _, pair := range [][2]string{
		{assumption + strings.Repeat(" ", 4096-len(assumption)), " "},
		{strings.Replace(assumption, "orders", strings.Repeat(`\u00e9`, 48), 1), ""},
		{strings.Replace(assumption, "cache", strings.Repeat("\u00e9", 128), 1), ""},
	} {
		if _, err := parse([]byte(pair[0]), false); err != nil {
			t.Fatal(err)
		}
		if pair[1] != "" {
			reject(t, pair[0]+pair[1])
		} else {
			reject(t, strings.Replace(strings.Replace(pair[0], "\u00e9", "\u00e9x", 1), `\u00e9`, `\u00e9x`, 1))
		}
	}
	record := func(count, width int) string {
		return `{"kind":"change","topic":"a","commit":"b","effect":"c","paths":["` + strings.Repeat(`x","`, count-1) + strings.Repeat("a", width) + `"]}`
	}
	if _, err := parse([]byte(record(8, 1)), false); err != nil {
		t.Fatal(err)
	}
	reject(t, record(9, 1))
	s := strings.Replace(record(4, 1), `"x","x","x"`, strings.Repeat(`"`+strings.Repeat("x", 252)+`",`, 2)+`"`+strings.Repeat("x", 254)+`"`, 1)
	if _, err := parse([]byte(s), false); err != nil {
		t.Fatal(err)
	}
	reject(t, strings.Replace(s, `"a"]`, `"aa"]`, 1))
}

func TestFiltersAndCorrections(t *testing.T) {
	for _, s := range []string{`{"kind":"finding","after":1}`, `{"id":2,"link_after":3}`, `{"topic":"orders","path":"a"}`} {
		if _, err := parse([]byte(s), true); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range []string{`{}`, `{"after":1}`, `{"topic":"x","link_after":1}`, `{"id":1,"after":1,"link_after":1}`, `{"id":1,"issue":2}`, `{"topic":"` + strings.Repeat("x", 49) + `"}`} {
		if _, err := parse([]byte(s), true); err == nil {
			t.Fatal(s)
		}
	}
	prefix := strings.TrimSuffix(assumption, "}") + ","
	for _, suffix := range []string{`"conflicts_with":1}`, `"replaces":1,"reason":"new data"}`} {
		if _, err := parse([]byte(prefix+suffix), false); err != nil {
			t.Fatal(err)
		}
	}
	for _, suffix := range []string{`"replaces":1}`, `"reason":"x"}`, `"replaces":1,"reason":"x","conflicts_with":2}`} {
		reject(t, prefix+suffix)
	}
}
