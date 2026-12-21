package codex

import (
	"regexp"
	"strings"
	"testing"
)

func TestRuleCoverage(t *testing.T) {
	t.Parallel()
	large := strings.Repeat("r", 12000)
	rules := map[string]string{"rules tests": large, "rules added 1": "added"}
	identify := func(c string) []string { return []string{c} }
	zero := 0
	h := hook{HandlerType: "command", EventName: "sessionStart", Command: "rules tests", Key: "test", Enabled: true, TrustStatus: "trusted", AdditionalContextLimit: &zero}
	second := h
	second.Command = "rules added 1"
	short := h
	short.AdditionalContextLimit = nil
	for _, tt := range []struct {
		hooks             []hook
		missing, disabled int
	}{
		{nil, 2, 0}, {[]hook{h}, 1, 0}, {[]hook{h, second}, 0, 0}, {[]hook{short, h, second}, 0, 1}, {[]hook{short}, 2, 1},
	} {
		got, off, err := missingRules(tt.hooks, rules, identify)
		if err != nil || len(got) != tt.missing || len(off) != tt.disabled {
			t.Fatalf("missing %v, disabled %v, error %v", got, off, err)
		}
	}
}

func TestCombinedRuleHooks(t *testing.T) {
	t.Parallel()
	rules := map[string]string{"rules tests": "first\n", "rules checklists": "second\n"}
	identify := func(c string) []string { return strings.Split(c, "; ") }
	limit := 10
	h := hook{EventName: "sessionStart", Key: "combined", Enabled: true, TrustStatus: "trusted", AdditionalContextLimit: &limit}
	for _, cmd := range []string{"rules tests; rules checklists", "rules tests; rules tests"} {
		h.Command = cmd
		missing, off, err := missingRules([]hook{h}, rules, identify)
		if err != nil || len(missing) != 2 || len(off) != 1 {
			t.Fatalf("%s: missing %v, disabled %v, error %v", cmd, missing, off, err)
		}
		limit = 0
	}
	h.Matcher = "["
	if _, _, err := missingRules([]hook{h}, rules, identify); err == nil || !strings.Contains(err.Error(), h.Key) {
		t.Fatalf("bad matcher: %v", err)
	}
}

func TestManagedRules(t *testing.T) {
	t.Parallel()
	rules := map[string]string{"rules tests": "active"}
	identify := func(c string) []string { return []string{c} }
	required := hook{EventName: "sessionStart", Command: "rules tests", Key: "managed", Enabled: true, IsManaged: true}
	required.Matcher = "*"
	empty := required
	empty.Key, empty.Command = "unused", "rules added 10"
	other := required
	other.Key, other.IsManaged, other.TrustStatus = "user", false, "trusted"
	got, off, err := missingRules([]hook{other, required, empty}, rules, identify)
	if err != nil || len(got) != 0 || len(off) != 1 || !strings.Contains(off[0], "user") {
		t.Fatalf("required topic: missing %v, disabled %v, error %v", got, off, err)
	}
	if _, _, err := missingRules([]hook{required, required}, rules, identify); err == nil {
		t.Fatal("startup accepted duplicate managed rules")
	}
}

func TestTrustOnlyGeneratedHook(t *testing.T) {
	t.Parallel()
	zero := 0
	h := hook{HandlerType: "command", EventName: "sessionStart", Key: "flags:session:0", Source: "sessionFlags", SourcePath: "flags", CurrentHash: "hash", Command: "load", AdditionalContextLimit: &zero, Enabled: true}
	required := []RequiredHook{{Event: "SessionStart", Command: "load", ContextLimit: true}}
	for _, change := range []string{"", "hash", "source", "disabled"} {
		read := func(_ string, args []string) (settings, error) {
			current := h
			if strings.Contains(strings.Join(args, " "), "trusted_hash") {
				current.TrustStatus = "trusted"
				switch change {
				case "hash":
					current.CurrentHash = "different"
				case "source":
					current.Source = "project"
				case "disabled":
					current.Enabled = false
				}
			}
			return settings{Hooks: []hook{current}}, nil
		}
		flags, err := configure(".", nil, nil, required, read, func(settings) error { return nil })
		if change == "" && (err != nil || !strings.Contains(strings.Join(flags, " "), `"flags:session:0"={trusted_hash="hash"}`)) || change != "" && (err == nil || !strings.Contains(err.Error(), "trust")) {
			t.Errorf("change %q: %v, %v", change, flags, err)
		}
	}
}

func TestStopHooksRequireBothHandlers(t *testing.T) {
	t.Parallel()
	cleanup := approvalHooks("server")
	required := []RequiredHook{cleanup[len(cleanup)-1], commandHook("Stop", "", "turn")}
	trust := false
	read := func(_ string, args []string) (settings, error) {
		flags := strings.Join(args, " ")
		if strings.Count(flags, "hooks.Stop=") != 1 || strings.Count(flags, "mcp_tool") != 1 || !strings.Contains(flags, "turn") {
			t.Fatalf("flags %s", flags)
		}
		h := hook{EventName: "stop", Key: "flags:0", Source: "sessionFlags", SourcePath: "flags", CurrentHash: "cleanup", Enabled: true, TrustStatus: "trusted", HandlerType: "mcpTool", Server: "server", Tool: "check"}
		cmd := hook{EventName: "stop", Key: "flags:1", Source: "sessionFlags", SourcePath: "flags", CurrentHash: "turn", Enabled: true, HandlerType: "command", Command: "turn"}
		if trust && strings.Contains(flags, "trusted_hash") {
			cmd.TrustStatus = "trusted"
		}
		return settings{Hooks: []hook{h, cmd}}, nil
	}
	if _, err := configure("", nil, nil, required, read, func(settings) error { return nil }); err == nil || !strings.Contains(err.Error(), "Stop hook lacks trust") {
		t.Fatalf("untrusted Stop: %v", err)
	}
	trust = true
	if _, err := configure("", nil, nil, required, read, func(settings) error { return nil }); err != nil {
		t.Fatalf("trusted Stop: %v", err)
	}
}

func TestContextLimitOnlyForEventsThatEmitContext(t *testing.T) {
	t.Parallel()
	zero := 0
	for _, c := range []struct {
		event string
		limit *int
		ok    bool
	}{
		{"Stop", nil, true},
		{"Stop", &zero, false},
		{"SessionStart", &zero, true},
		{"SessionStart", nil, false},
	} {
		required := commandHook(c.event, "", "run")
		if strings.Contains(required.Definition, "additionalContextLimit") != (c.event != "Stop") {
			t.Errorf("%s definition %s", c.event, required.Definition)
		}
		h := hook{EventName: strings.ToLower(c.event[:1]) + c.event[1:], Key: "flags:0", Source: "sessionFlags", SourcePath: "flags", CurrentHash: "hash", Enabled: true, TrustStatus: "trusted", HandlerType: "command", Command: "run", AdditionalContextLimit: c.limit}
		read := func(string, []string) (settings, error) { return settings{Hooks: []hook{h}}, nil }
		_, err := configure("", nil, nil, []RequiredHook{required}, read, func(settings) error { return nil })
		if c.ok && err != nil || !c.ok && (err == nil || !strings.Contains(err.Error(), c.event)) {
			t.Errorf("%s with limit %v: %v", c.event, c.limit, err)
		}
	}
}

func TestMatchersAvoidCaret(t *testing.T) {
	t.Parallel()
	required := append(approvalHooks("server"), commandHook("SessionStart", startupMatcher, "load"))
	for _, r := range required {
		if strings.Contains(r.Definition+r.Matcher, "^") {
			t.Errorf("%s hook has a caret: %s %s", r.Event, r.Matcher, r.Definition)
		}
		if r.Matcher == "" {
			continue
		}
		want, other := "Bash", "mcp__x__Bash"
		if r.Event == "SessionStart" {
			want, other = "startup", "resume"
		}
		re := regexp.MustCompile(r.Matcher)
		if !re.MatchString(want) || re.MatchString(other) || re.MatchString(want+"x") {
			t.Errorf("%s matcher %s", r.Event, r.Matcher)
		}
	}
}
