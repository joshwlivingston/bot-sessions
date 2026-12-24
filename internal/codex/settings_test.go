package codex

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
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

func TestDisableRepoApproval(t *testing.T) {
	t.Parallel()
	var s settings
	s.Config.Servers = map[string]struct {
		Command           string
		Args              []string
		Enabled, Required bool
		ApprovalMode      string `json:"default_tools_approval_mode"`
	}{ServerName: {Command: "bot-sessions", Enabled: true}}
	approval := hook{Key: "repo:pre", EventName: "preToolUse", HandlerType: "mcpTool", Server: ServerName, Tool: "check", Enabled: true, TrustStatus: "trusted"}
	untrusted := approval
	untrusted.Key, untrusted.TrustStatus = "repo:stop", "untrusted"
	other := approval
	other.Key, other.Server = "repo:other", "other"
	sh, _ := projectRulesCommand("rules tests")
	zero := 0
	rule := hook{Key: "repo:rules", EventName: "sessionStart", HandlerType: "command", Command: sh, Enabled: true, TrustStatus: "trusted", AdditionalContextLimit: &zero}
	s.Hooks = []hook{approval, untrusted, other, rule}
	flags, state, err := disableRepoApproval(s)
	if want := []string{"-c", `mcp_servers.bot_sessions={command="bot-sessions",enabled=false}`}; err != nil || !slices.Equal(flags, want) {
		t.Errorf("flags = %q, %v, want %q", flags, err, want)
	}
	if want := []string{`"repo:pre"={enabled=false}`}; !slices.Equal(state, want) {
		t.Errorf("state = %q, want %q", state, want)
	}
	identify := func(c string) []string { return regexp.MustCompile(`rules \w+`).FindAllString(c, -1) }
	missing, off, err := missingRules(s.Hooks, map[string]string{"rules tests": "text", "rules writing": "more"}, identify)
	if err != nil || len(off) != 0 || !maps.Equal(missing, map[string]string{"rules writing": "more"}) {
		t.Errorf("missing = %v, disabled %v, error %v, want the repository's rule hook kept", missing, off, err)
	}
	s.Config.Servers = nil
	if flags, _, _ := disableRepoApproval(s); flags != nil {
		t.Errorf("flags without the server = %q, want none", flags)
	}
	managed := approval
	managed.IsManaged = true
	s.Hooks = []hook{managed}
	if _, _, err := disableRepoApproval(s); err == nil || !strings.Contains(err.Error(), "repo:pre") {
		t.Errorf("managed approval hook: %v, want an error that names it", err)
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
	required := []RequiredHook{{Event: "SessionStart", Command: "load", ContextLimit: &zero}}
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
	stop := []field{{"type", "mcp_tool"}, {"server", "server"}, {"tool", "check"}, {"input", []field{{"event", "Stop"}}}}
	required := []RequiredHook{{Event: "Stop", Server: "server", Tool: "check", Definition: tomlValue(stop)}, commandHook("Stop", "", "turn")}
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

func TestRulesHooks(t *testing.T) {
	t.Parallel()
	limit, zero := mcpContextLimit, 0
	third := strings.Repeat("x", 13000)
	calls := []string{"rules tests", "rules loaded", "rules writing-style", "rules comments", "rules checklists"}
	missing := map[string]string{"rules tests": third, "rules writing-style": third + "y", "rules comments": third + "z", "rules checklists": third}
	required, err := rulesHooks("server", calls, missing)
	if err != nil {
		t.Fatal(err)
	}
	want := []struct{ calls, hash, status string }{
		{`["rules tests","rules writing-style","rules comments"]`, RuleHash(third + "\n\n" + third + "y\n\n" + third + "z"), "Loading bot-sessions rules, part 1 of 2"},
		{`["rules checklists"]`, RuleHash(third), "Loading bot-sessions rules, part 2 of 2"},
	}
	if len(required) != len(want) {
		t.Fatalf("%d hooks, want %d", len(required), len(want))
	}
	var listed []hook
	for i, r := range required {
		if w := `{type="mcp_tool",server="server",tool="rules",input={cwd="${cwd}",calls=` + want[i].calls + `,hash="` + want[i].hash + `"},statusMessage="` + want[i].status + `",additionalContextLimit=10000,onFailure="block"}`; r.Definition != w || r.Status != want[i].status {
			t.Errorf("hook %d: %s\nwant %s", i, r.Definition, w)
		}
		listed = append(listed, hook{EventName: "sessionStart", Key: fmt.Sprintf("flags:%d", i), Source: "sessionFlags", SourcePath: "flags", CurrentHash: fmt.Sprint("hash", i), Enabled: true, HandlerType: "mcpTool", Server: "server", Tool: "rules", Matcher: startupMatcher, StatusMessage: r.Status, AdditionalContextLimit: &limit})
	}
	one, err := rulesHooks("server", calls, map[string]string{"rules tests": "text"})
	if err != nil || len(one) != 1 || one[0].Status != "Loading bot-sessions rules" || !strings.Contains(one[0].Definition, `calls=["rules tests"]`) {
		t.Errorf("one hook: %v %v", one, err)
	}
	for _, c := range []struct {
		name string
		at   int
		edit func(*hook)
		want string
	}{
		{"match", 1, func(*hook) {}, ""},
		{"second unlimited", 1, func(h *hook) { h.AdditionalContextLimit = &zero }, "additionalContextLimit is 0 instead of 10000"},
		{"second default", 1, func(h *hook) { h.AdditionalContextLimit = nil }, "additionalContextLimit is null instead of 10000"},
		{"first unlimited", 0, func(h *hook) { h.AdditionalContextLimit = &zero }, "additionalContextLimit is 0 instead of 10000"},
		{"first default", 0, func(h *hook) { h.AdditionalContextLimit = nil }, "additionalContextLimit is null instead of 10000"},
		{"fallback", 1, func(h *hook) { h.StatusMessage = "Loading other rules" }, `status message is "Loading bot-sessions rules, part 1 of 2" instead of "Loading bot-sessions rules, part 2 of 2"`},
	} {
		read := func(_ string, args []string) (settings, error) {
			hooks := slices.Clone(listed)
			c.edit(&hooks[c.at])
			for i := range hooks {
				if strings.Contains(strings.Join(args, " "), fmt.Sprintf(`"flags:%d"={trusted_hash="hash%d"}`, i, i)) {
					hooks[i].TrustStatus = "trusted"
				}
			}
			return settings{Hooks: hooks}, nil
		}
		_, err := configure("", nil, nil, required, read, func(settings) error { return nil })
		if got := fmt.Sprint(err); c.want == "" && err != nil || c.want != "" && !strings.Contains(got, c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	if hooks, err := rulesHooks("server", calls, map[string]string{"rules tests": strings.Repeat("x", 4*mcpContextLimit)}); err != nil || len(hooks) != 1 {
		t.Errorf("rule at the limit: %d hooks, %v", len(hooks), err)
	}
	half := (4*mcpContextLimit - len(RulesSeparator)) / 2
	for _, c := range []struct{ extra, hooks int }{{0, 1}, {1, 2}} {
		pair := map[string]string{"rules tests": strings.Repeat("x", half), "rules comments": strings.Repeat("x", half+c.extra)}
		if hooks, err := rulesHooks("server", calls, pair); err != nil || len(hooks) != c.hooks {
			t.Errorf("two rules joined to %d bytes: %d hooks, %v, want %d", 2*half+len(RulesSeparator)+c.extra, len(hooks), err, c.hooks)
		}
	}
	if _, err := rulesHooks("server", calls, map[string]string{"rules tests": "text", "rules comments": strings.Repeat("x", 4*mcpContextLimit+1)}); err == nil || err.Error() != "bot-sessions rules comments prints 40001 bytes, and a Codex hook loads at most 40000 bytes whole; shorten the rule" {
		t.Errorf("rule over the limit: %v", err)
	}
}

func TestMatchersAvoidCaret(t *testing.T) {
	t.Parallel()
	rules, err := rulesHooks("server", []string{"rules tests"}, map[string]string{"rules tests": "text"})
	if err != nil {
		t.Fatal(err)
	}
	required := append(approvalHooks("server"), rules...)
	for _, r := range required {
		if strings.Contains(r.Definition+r.Matcher, "^") {
			t.Errorf("%s hook has a caret: %s %s", r.Event, r.Matcher, r.Definition)
		}
		if r.Matcher == "" {
			continue
		}
		want, other := "mcp__server__run", "Bash"
		if r.Event == "SessionStart" {
			want, other = "startup", "resume"
		}
		re := regexp.MustCompile(r.Matcher)
		if !re.MatchString(want) || re.MatchString(other) || re.MatchString(want+"x") {
			t.Errorf("%s matcher %s", r.Event, r.Matcher)
		}
	}
}

func TestMissingHookNamesField(t *testing.T) {
	t.Parallel()
	zero := 0
	required := commandHook("SessionStart", startupMatcher, "load")
	listed := hook{EventName: "sessionStart", Key: "flags:0", Source: "sessionFlags", SourcePath: "flags", CurrentHash: "hash", Enabled: true, TrustStatus: "trusted", HandlerType: "command", Command: "load", Matcher: startupMatcher, AdditionalContextLimit: &zero}
	for _, c := range []struct {
		name   string
		change func(*hook)
		want   string
	}{
		{"match", func(*hook) {}, ""},
		{"matcher", func(h *hook) { h.Matcher = "startup$" }, `couldn't enable the required Codex SessionStart hook: matcher is "startup$" instead of "\\Astartup\\z"`},
		{"key", func(h *hook) { h.Key = "other:0" }, `couldn't enable the required Codex SessionStart hook: key "other:0" lacks the source path "flags"`},
		{"limit", func(h *hook) { h.AdditionalContextLimit = nil }, "couldn't enable the required Codex SessionStart hook: additionalContextLimit is null instead of 0"},
		{"missing", func(h *hook) { h.EventName = "stop" }, "couldn't enable the required Codex SessionStart hook: Codex lists no SessionStart command hook from the session flags"},
	} {
		h := listed
		c.change(&h)
		read := func(string, []string) (settings, error) { return settings{Hooks: []hook{h}}, nil }
		_, err := configure("", nil, nil, []RequiredHook{required}, read, func(settings) error { return nil })
		got := ""
		if err != nil {
			got = err.Error()
		}
		if got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestPermissionFlags(t *testing.T) {
	t.Parallel()
	const plans = `C:\projects\app\plans`
	for _, c := range []struct {
		name    string
		base    base
		want    []string
		profile string
	}{
		{name: "custom", base: base{parent: "mine"}, want: []string{`p.extends="mine"`, `p.filesystem={"C:\\projects\\app\\plans"="write"}`}, profile: "p"},
		{name: "workspace", base: base{parent: ":workspace"}, want: []string{`p.extends=":workspace"`, `p.filesystem={"C:\\projects\\app\\plans"="write"}`}, profile: "p"},
		{name: "workspace-write keys", base: base{parent: ":workspace", roots: []string{"/srv/shared"}, network: true, excludeTmp: true, excludeSlashTmp: true}, want: []string{`p.extends=":workspace"`, `p.filesystem={"/srv/shared"="write","C:\\projects\\app\\plans"="write",":tmpdir"="read",":slash_tmp"="read"}`, "p.network.enabled=true"}, profile: "p"},
		{name: "full access", base: base{parent: ":danger-full-access"}, profile: ":danger-full-access"},
	} {
		flags, profile := permissionFlags("p", c.base, []string{plans})
		var want []string
		for _, w := range c.want {
			want = append(want, "-c", "permissions."+w)
		}
		if want != nil {
			want = append(want, "-c", `default_permissions="p"`)
		}
		if !slices.Equal(flags, want) || profile != c.profile {
			t.Errorf("%s: flags %q, profile %q, want %q, %q", c.name, flags, profile, want, c.profile)
		}
	}
}

func TestSandboxBase(t *testing.T) {
	t.Parallel()
	text := func(v string) *string { return &v }
	yes := true
	const wt, root = "/repo/.bot-sessions/worktrees/x", "/repo"
	trust := func(folder, level string) sandboxLayer {
		var l sandboxLayer
		l.Projects = map[string]struct {
			Trust *string `json:"trust_level" toml:"trust_level"`
		}{folder: {Trust: text(level)}}
		return l
	}
	windows := sandboxLayer{}
	windows.Windows.Sandbox = text("elevated")
	user := sandboxLayer{Type: "user", File: "/home/a/.codex/config.toml"}
	workspace := sandboxLayer{Type: "user", File: "/home/a/.codex/config.toml", Sandbox: text("workspace-write")}
	keys := workspace
	keys.Write.Roots = &[]string{"/srv"}
	keys.Write.Network, keys.Write.ExcludeTmp = &yes, &yes
	lower := sandboxLayer{Type: "user", File: "/home/a/.codex/config.toml", Sandbox: text("read-only")}
	lower.Write.Roots, lower.Write.ExcludeSlashTmp = &[]string{"/ignored"}, &yes
	for _, c := range []struct {
		name   string
		layers []sandboxLayer
		goos   string
		want   base
	}{
		{"default_permissions over sandbox_mode", []sandboxLayer{{Sandbox: text("read-only")}, {Permissions: text("mine")}}, "linux", base{parent: "mine"}},
		{"read-only default_permissions", []sandboxLayer{{Type: "profile", File: "/home/a/.codex/p1.config.toml", Permissions: text(":read-only")}, user}, "linux", base{parent: ":read-only", access: &agent.AccessError{Cause: "Codex starts the session read-only because of default_permissions.", File: "/home/a/.codex/p1.config.toml", Fix: `Set default_permissions = ":workspace", or remove the line.`}}},
		{"read-only default_permissions flag", []sandboxLayer{{Type: "sessionFlags", Permissions: text(":read-only")}, user}, "linux", base{parent: ":read-only", access: &agent.AccessError{Cause: "Codex starts the session read-only because of a -c flag.", Fix: "Remove the -c flag that sets default_permissions from the Codex command."}}},
		{"read-only default_permissions from a device policy", []sandboxLayer{{Type: "mdm", Permissions: text(":read-only")}, user}, "linux", base{parent: ":read-only", access: &agent.AccessError{Cause: "A device policy sets default_permissions to read-only.", Fix: "Ask the administrator who manages it."}}},
		{"read-only sandbox_mode from a managed file", []sandboxLayer{{Type: "legacyManagedConfigTomlFromFile", File: "/etc/codex/managed_config.toml", Sandbox: text("read-only")}, workspace}, "linux", base{parent: ":read-only", access: &agent.AccessError{Cause: "Codex starts the session read-only because of sandbox_mode.", File: "/etc/codex/managed_config.toml", Fix: `Set sandbox_mode = "workspace-write". If you can't edit the file, ask the administrator who manages it.`}}},
		{"higher layer wins per key", []sandboxLayer{keys, lower}, "linux", base{parent: ":workspace", roots: []string{"/srv"}, network: true, excludeTmp: true, excludeSlashTmp: true}},
		{"sandbox_mode read-only", []sandboxLayer{lower, workspace}, "linux", base{parent: ":read-only", access: &agent.AccessError{Cause: "Codex starts the session read-only because of sandbox_mode.", File: "/home/a/.codex/config.toml", Fix: `Set sandbox_mode = "workspace-write".`}}},
		{"sandbox_mode read-only flag", []sandboxLayer{{Type: "sessionFlags", Sandbox: text("read-only")}, workspace}, "linux", base{parent: ":read-only", access: &agent.AccessError{Cause: "Codex starts the session read-only because of a -c flag.", Fix: "Remove the -c flag that sets sandbox_mode from the Codex command."}}},
		{"full access", []sandboxLayer{{Sandbox: text("danger-full-access")}}, "windows", base{parent: ":danger-full-access"}},
		{"trusted worktree", []sandboxLayer{trust(wt, "trusted")}, "linux", base{parent: ":workspace"}},
		{"trusted main worktree", []sandboxLayer{trust(root+"/", "trusted")}, "linux", base{parent: ":workspace"}},
		{"untrusted", []sandboxLayer{trust(root, "untrusted")}, "linux", base{parent: ":workspace"}},
		{"case on Windows", []sandboxLayer{trust(`C:\Repo`, "trusted"), windows}, "windows", base{parent: ":workspace"}},
		{"missing trust_level", []sandboxLayer{trust("/other", "trusted"), user}, "linux", base{parent: ":read-only", access: &agent.AccessError{Cause: "Codex runs an untrusted project read-only.", File: "/home/a/.codex/config.toml", Fix: "Add these lines:\n  [projects.'/repo']\n  trust_level = \"trusted\""}}},
		{"Windows without windows.sandbox", []sandboxLayer{workspace}, "windows", base{parent: ":read-only", access: &agent.AccessError{Cause: "Codex runs this project read-only on Windows until windows.sandbox is set.", File: "/home/a/.codex/config.toml", Fix: "Add these lines:\n  [windows]\n  sandbox = \"elevated\""}}},
		{"Windows with windows.sandbox", []sandboxLayer{workspace, windows}, "windows", base{parent: ":workspace"}},
		{"Windows default_permissions", []sandboxLayer{{Permissions: text(":workspace")}}, "windows", base{parent: ":workspace"}},
	} {
		w, r := wt, root
		if c.goos == "windows" && c.name == "case on Windows" {
			w, r = `C:\Repo\.bot-sessions\worktrees\x`, `c:\repo`
		}
		got, err := sandboxBase(c.layers, w, r, c.goos)
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, %v, want %+v", c.name, got, err, c.want)
		}
	}
	if _, err := sandboxBase([]sandboxLayer{{Sandbox: text("open")}}, wt, root, "linux"); err == nil || err.Error() != `Codex lacks the sandbox mode "open" from sandbox_mode = "open"` {
		t.Errorf("unknown mode: %v", err)
	}
}

func TestCheckSandbox(t *testing.T) {
	t.Parallel()
	text := func(v string) *string { return &v }
	const dir, root, file = "/repo", "/repo", "/home/a/.codex/config.toml"
	folders := []string{"/tmp", "/repo/plans"}
	user := func(edit func(*sandboxLayer)) layer {
		l := layer{Name: layerName{Type: "user", File: file}}
		l.Config.Projects = map[string]struct {
			Trust *string `json:"trust_level" toml:"trust_level"`
		}{root: {Trust: text("trusted")}}
		l.Config.Windows.Sandbox = text("elevated")
		if edit != nil {
			edit(&l.Config)
		}
		return l
	}
	managed := layer{Name: layerName{Type: "legacyManagedConfigTomlFromFile", File: "/etc/codex/managed_config.toml"}, Config: sandboxLayer{Permissions: text(":workspace")}}
	refused := &agent.AccessError{Cause: "Codex's sandbox refused a test file in /tmp.", File: file, Fix: "Check the [permissions] tables in the file, then retry.", Output: "denied"}
	for _, c := range []struct {
		name   string
		layers []layer
		goos   string
		// final lists the layers with the check's flags, or nil for the
		// same layers with the check's profile.
		final []layer
		probe error
		want  error
	}{
		{"untrusted project", []layer{user(func(l *sandboxLayer) { l.Projects = nil })}, "linux", nil, nil,
			&agent.AccessError{Cause: "Codex runs an untrusted project read-only.", File: file, Fix: "Add these lines:\n  [projects.'/repo']\n  trust_level = \"trusted\""}},
		{"read-only sandbox_mode", []layer{user(func(l *sandboxLayer) { l.Sandbox = text("read-only") })}, "linux", nil, nil,
			&agent.AccessError{Cause: "Codex starts the session read-only because of sandbox_mode.", File: file, Fix: `Set sandbox_mode = "workspace-write".`}},
		{"Windows without windows.sandbox", []layer{user(func(l *sandboxLayer) { l.Windows.Sandbox = nil })}, "windows", nil, nil,
			&agent.AccessError{Cause: "Codex runs this project read-only on Windows until windows.sandbox is set.", File: file, Fix: "Add these lines:\n  [windows]\n  sandbox = \"elevated\""}},
		{"managed default_permissions", []layer{user(nil)}, "linux", []layer{managed, user(nil)}, nil,
			&agent.AccessError{Cause: "A managed config replaces the session's permissions profile.", File: "/etc/codex/managed_config.toml", Fix: "Remove default_permissions from the file, or ask the administrator who manages it."}},
		{"refused probe", []layer{user(nil)}, "linux", nil, refused, refused},
	} {
		read := func(_ string, flags []string) (settings, error) {
			var s settings
			s.Layers = c.layers
			if len(flags) > len(approveForMe) {
				s.Config.Permissions = "bot_sessions_check"
				if c.final != nil {
					s.Layers, s.Config.Permissions = c.final, ":workspace"
				}
			}
			return s, nil
		}
		probe := func(string, []string, []string, string, []string, string) error { return c.probe }
		if got := checkSandbox(dir, root, folders, c.goos, read, probe); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}

	var gotProfile string
	var gotFolders, firstFlags []string
	read := func(_ string, flags []string) (settings, error) {
		var s settings
		s.Layers = []layer{user(nil)}
		if firstFlags == nil {
			firstFlags = flags
		}
		if len(flags) > len(approveForMe) {
			s.Config.Permissions = "bot_sessions_check"
		}
		return s, nil
	}
	probe := func(_ string, _, _ []string, profile string, folders []string, _ string) error {
		gotProfile, gotFolders = profile, folders
		return nil
	}
	if err := checkSandbox(dir, root, folders, "windows", read, probe); err != nil {
		t.Errorf("trusted project: %v", err)
	}
	if !slices.Equal(firstFlags, approveForMe) {
		t.Errorf("first read got flags %q, want %q", firstFlags, approveForMe)
	}
	if gotProfile != "bot_sessions_check" || !slices.Equal(gotFolders, folders) {
		t.Errorf("probe got profile %q and folders %q, want bot_sessions_check and %q", gotProfile, gotFolders, folders)
	}

	reads := 0
	full := func(_ string, flags []string) (settings, error) {
		reads++
		var s settings
		s.Layers = []layer{user(func(l *sandboxLayer) { l.Sandbox = text("danger-full-access") })}
		return s, nil
	}
	var gotFlags []string
	probe = func(_ string, flags, _ []string, profile string, _ []string, _ string) error {
		gotFlags, gotProfile = flags, profile
		return nil
	}
	if err := checkSandbox(dir, root, folders, "linux", full, probe); err != nil || reads != 1 || !slices.Equal(gotFlags, approveForMe) || gotProfile != ":danger-full-access" {
		t.Errorf("full access: %v, %d reads, flags %q, profile %q, want one read and the profile :danger-full-access with flags %q", err, reads, gotFlags, gotProfile, approveForMe)
	}
}

func TestReplacedPermissions(t *testing.T) {
	t.Parallel()
	text := func(v string) *string { return &v }
	const name, file = "bot_sessions_x", "/etc/codex/managed_config.toml"
	flags := layer{Name: layerName{Type: "sessionFlags"}, Config: sandboxLayer{Permissions: text(name)}}
	device := &agent.AccessError{Cause: "A device policy replaces the session's permissions profile.", Fix: "Ask the administrator who manages it."}
	for _, c := range []struct {
		name   string
		layers []layer
		want   *agent.AccessError
	}{
		{"managed file", []layer{{Name: layerName{Type: "legacyManagedConfigTomlFromFile", File: file}, Config: sandboxLayer{Permissions: text(":read-only")}}, flags}, &agent.AccessError{Cause: "A managed config replaces the session's permissions profile.", File: file, Fix: "Remove default_permissions from the file, or ask the administrator who manages it."}},
		{"device policy layer", []layer{{Name: layerName{Type: "legacyManagedConfigTomlFromMdm"}, Config: sandboxLayer{Permissions: text(":read-only")}}, flags}, device},
		{"outside the layers", []layer{flags}, device},
	} {
		if got := replaced(c.layers, name); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestProfileLayer(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	user := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(filepath.Join(dir, "p1.config.toml"), []byte("sandbox_mode = \"read-only\"\n[sandbox_workspace_write]\nwritable_roots = [\"/srv\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mode := func(v string) sandboxLayer { return sandboxLayer{Sandbox: &v} }
	layers := []layer{
		{Name: layerName{Type: "project"}, Config: mode("danger-full-access"), DisabledReason: "untrusted"},
		{Name: layerName{Type: "user", File: user}, Config: mode("workspace-write")},
	}
	project := filepath.Join(dir, "repo", ".codex")
	for _, c := range []struct {
		name, profile string
		layers        []layer
		want, file    string
	}{
		{"profile over user", "p1", layers, "read-only", filepath.Join(dir, "p1.config.toml")},
		{"project over profile", "p1", append([]layer{{Name: layerName{Type: "project", DotCodexFolder: project}, Config: mode("danger-full-access")}}, layers...), "danger-full-access", filepath.Join(project, "config.toml")},
		{"missing profile", "p2", layers, "workspace-write", user},
		{"without profile", "", layers, "workspace-write", user},
	} {
		keys, err := sandboxLayers(c.layers, c.profile)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got, l := first(keys, func(l sandboxLayer) *string { return l.Sandbox }); got == nil || *got != c.want || l.File != c.file {
			t.Errorf("%s: sandbox_mode %v from %q, want %s from %q", c.name, got, l.File, c.want, c.file)
		}
	}
	keys, _ := sandboxLayers(layers, "p1")
	if roots, _ := first(keys, func(l sandboxLayer) *[]string { return l.Write.Roots }); roots == nil || !slices.Equal(*roots, []string{"/srv"}) {
		t.Errorf("writable_roots %v", roots)
	}
}

func TestProfileRefusesApprovalSettings(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	user := filepath.Join(dir, "config.toml")
	for _, c := range []struct{ text, want string }{
		{"model = \"x\"\n", ""},
		{"[hooks]\n", "the Codex setting hooks in %s conflicts with session approval"},
		{"approvals_reviewer = \"auto_review\"\n", "the Codex setting approvals_reviewer in %s conflicts with session approval"},
		{"[mcp_servers.x]\ncommand = \"x\"\n", "the Codex setting mcp_servers in %s conflicts with session approval"},
		{"[shell_environment_policy]\ninherit = \"all\"\n", "the Codex setting shell_environment_policy in %s conflicts with session approval"},
		{"[features]\nhooks = false\n", "features.hooks is false in %s; enable features.hooks to start a Codex session"},
		{"[features]\ncodex_hooks = false\n", "features.codex_hooks is false in %s; enable features.hooks to start a Codex session"},
	} {
		file := filepath.Join(dir, "p.config.toml")
		if err := os.WriteFile(file, []byte(c.text), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := readProfile(user, "p")
		got, want := fmt.Sprint(err), "<nil>"
		if c.want != "" {
			want = fmt.Sprintf(c.want, file)
		}
		if got != want {
			t.Errorf("%q: %s, want %s", c.text, got, want)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "p.config.toml"), []byte("sandbox_mode = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readProfile(user, "p"); err == nil || !strings.HasPrefix(err.Error(), "reading the Codex profile "+filepath.Join(dir, "p.config.toml")+": toml: ") {
		t.Errorf("wrong type: %v", err)
	}
}

func TestProfileName(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		own  []string
		want string
	}{
		{nil, ""}, {[]string{"-p", "mine"}, "mine"}, {[]string{"-p=mine"}, "mine"}, {[]string{"--profile=mine"}, "mine"}, {[]string{"--profile", "mine"}, "mine"},
	} {
		if got := profileName(c.own); got != c.want {
			t.Errorf("profileName(%q) = %q, want %q", c.own, got, c.want)
		}
	}
}

func TestConfigFlagsProfile(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ args, profile []string }{
		{[]string{"-p", "mine", "-c", "model=x", "go"}, []string{"-p", "mine"}},
		{[]string{"--profile=mine", "-c", "model=x"}, []string{"--profile=mine"}},
		{[]string{"-pmine", "-c", "model=x"}, []string{"-p=mine"}},
		{[]string{"-c", "model=x", "--model", "test"}, nil},
	} {
		o, err := configFlags(c.args)
		if err != nil || !slices.Equal(o.flags, []string{"-c", "model=x"}) || !slices.Equal(o.profile, c.profile) {
			t.Errorf("%q: %+v, %v", c.args, o, err)
		}
	}
}

func TestConfigFlagsApproveForMe(t *testing.T) {
	t.Parallel()
	o, err := configFlags([]string{"--approve-for-me", "-c", "model=x", "go"})
	if want := []string{"-c", `sandbox_mode="workspace-write"`, "-c", `approval_policy="on-request"`, "-c", "model=x"}; err != nil || !slices.Equal(o.flags, want) {
		t.Errorf("--approve-for-me: flags %q, %v, want %q", o.flags, err, want)
	}
	for _, c := range []struct {
		args   []string
		option string
	}{
		{[]string{"-s", "workspace-write"}, "-s"},
		{[]string{"-sread-only"}, "-s"},
		{[]string{"--sandbox=workspace-write"}, "--sandbox"},
		{[]string{"-a", "never"}, "-a"},
		{[]string{"-anever"}, "-a"},
		{[]string{"--ask-for-approval", "never"}, "--ask-for-approval"},
		{[]string{"--dangerously-bypass-approvals-and-sandbox"}, "--dangerously-bypass-approvals-and-sandbox"},
		{[]string{"--yolo"}, "--yolo"},
	} {
		_, err := configFlags(append([]string{"--approve-for-me"}, c.args...))
		if want := "the Codex option " + c.option + " conflicts with --approve-for-me, which every bot-sessions Codex session starts with"; err == nil || err.Error() != want {
			t.Errorf("%q: %v, want %q", c.args, err, want)
		}
	}
	for _, key := range []string{"sandbox_mode", "approval_policy"} {
		_, err := configFlags([]string{"--approve-for-me", "-c", key + `="never"`})
		if want := "the Codex setting " + key + " conflicts with --approve-for-me, which every bot-sessions Codex session starts with"; err == nil || err.Error() != want {
			t.Errorf("-c %s: %v, want %q", key, err, want)
		}
	}
	if o, err := configFlags([]string{"--", "-s", "read-only"}); err != nil || o.flags != nil {
		t.Errorf("after --: %+v, %v", o, err)
	}
}

func TestProbeCommandKeepsExistingFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "plan.md"), []byte("kept"), 0o644); err != nil {
		t.Fatal(err)
	}
	argv := probeCommand(dir, "plan.md")
	if err := exec.Command(argv[0], argv[1:]...).Run(); err == nil {
		t.Fatal("the probe overwrote an existing file")
	}
	if data, err := os.ReadFile(filepath.Join(dir, "plan.md")); err != nil || string(data) != "kept" {
		t.Fatalf("file after the probe: %q, %v", data, err)
	}
	argv = probeCommand(dir, "new.md")
	if out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput(); err != nil {
		t.Fatalf("new file: %v: %s", err, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "new.md")); !os.IsNotExist(err) {
		t.Fatalf("the probe left its file: %v", err)
	}
}

func TestCheckHooks(t *testing.T) {
	t.Parallel()
	const self = "bot-sessions"
	identify := func(command string) []string {
		if strings.Contains(command, "rules tests") {
			return []string{"rules tests"}
		}
		return nil
	}
	rules := map[string]string{"rules tests": "Tests run in CI."}
	turn := HookProgram(self) + " session-hook --codex"
	required := append(approvalHooks("bot_sessions_check"), commandHook("UserPromptSubmit", "", turn), commandHook("Stop", "", turn))
	rulesRequired, err := rulesHooks("bot_sessions_check", []string{"rules tests"}, rules)
	if err != nil {
		t.Fatal(err)
	}
	required = append(required, rulesRequired...)
	repoHook := hook{Key: "/repo/.codex/hooks.json:session_start:0", Source: "project", SourcePath: "/repo/.codex/hooks.json", EventName: "sessionStart", HandlerType: "command", Command: "bot-sessions rules tests", Enabled: true, CurrentHash: "repo"}
	userLayer := layer{Name: layerName{Type: "user", File: "/home/me/.codex/config.toml"}}
	off := userLayer
	off.Config.Features = map[string]any{"hooks": false}
	on := layer{Name: layerName{Type: "project", File: "/repo/.codex/config.toml"}}
	on.Config.Features = map[string]any{"hooks": true}
	skipped := layer{Name: layerName{Type: "project", DotCodexFolder: "/repo/.codex"}, DisabledReason: "the project is untrusted"}
	skippedOff := skipped
	skippedOff.Config.Features = map[string]any{"hooks": false}
	steps := Codex{}.TrustSteps()
	for _, tt := range []struct {
		name          string
		layers        []layer
		features      map[string]any
		repo          []hook
		readErr       string
		trust         bool
		wantProblems  []string
		wantUntrusted []string
	}{
		{name: "control", layers: []layer{userLayer}, repo: []hook{{Key: repoHook.Key, Source: "project", SourcePath: repoHook.SourcePath, EventName: "sessionStart", HandlerType: "command", Command: "bot-sessions rules tests", Enabled: true, CurrentHash: "repo", TrustStatus: "trusted"}}, trust: true},
		{name: "hooks on over off", layers: []layer{on, off}, features: map[string]any{"hooks": true}, trust: true},
		{name: "hooks off elsewhere", layers: []layer{on}, features: map[string]any{"hooks": false}, readErr: "enable features.hooks to start a Codex session", trust: true,
			wantProblems: []string{"features.hooks = false in a config layer turns off the hooks that bot-sessions needs; remove the setting or set it to true"}},
		{name: "hooks off", layers: []layer{skippedOff, off}, features: map[string]any{"hooks": false}, readErr: "enable features.hooks to start a Codex session", trust: true,
			wantProblems: []string{"features.hooks = false in /home/me/.codex/config.toml turns off the hooks that bot-sessions needs; remove the setting or set it to true"}},
		{name: "unloadable", layers: []layer{userLayer}, readErr: "couldn't load the worktree's Codex hooks, check /hooks", trust: true,
			wantProblems: []string{"couldn't load the worktree's Codex hooks, check /hooks"}},
		{name: "managed keeps trust", layers: []layer{userLayer}, trust: false,
			wantProblems: []string{"the required Codex PreToolUse hook lacks trust, check /hooks and managed settings"}},
		{name: "untrusted repository hook", layers: []layer{userLayer}, repo: []hook{repoHook}, trust: true,
			wantUntrusted: []string{"Codex lacks trust for the bot-sessions hooks " + repoHook.Key, steps}},
		{name: "skipped project", layers: []layer{skipped, userLayer}, trust: true,
			wantUntrusted: []string{"Codex skips /repo/.codex: the project is untrusted", steps}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			read := func(_ string, args []string) (settings, error) {
				flags := strings.Join(args, " ")
				s := settings{Layers: tt.layers, Hooks: slices.Clone(tt.repo)}
				s.Config.Features = tt.features
				if strings.Contains(flags, "hooks.") {
					for i, r := range required {
						h := hook{Key: fmt.Sprintf("flags:%d", i), Source: "sessionFlags", SourcePath: "flags", EventName: r.Event, CurrentHash: "hash", HandlerType: r.handlerType(), Command: r.Command, Server: r.Server, Tool: r.Tool, Matcher: r.Matcher, StatusMessage: r.Status, Enabled: true, AdditionalContextLimit: r.ContextLimit}
						if tt.trust && strings.Contains(flags, "trusted_hash") {
							h.TrustStatus = "trusted"
						}
						s.Hooks = append(s.Hooks, h)
					}
				}
				if tt.readErr != "" {
					return s, fmt.Errorf("%s", tt.readErr)
				}
				return s, nil
			}
			problems, untrusted := checkHooks("/repo", self, rules, []string{"rules tests"}, identify, read)
			if !slices.Equal(problems, tt.wantProblems) || !slices.Equal(untrusted, tt.wantUntrusted) {
				t.Errorf("problems = %q, untrusted = %q, want %q and %q", problems, untrusted, tt.wantProblems, tt.wantUntrusted)
			}
		})
	}
}

func TestThreadWorkspace(t *testing.T) {
	b := base{parent: ":workspace", roots: []string{"/srv"}, network: true, excludeTmp: true, excludeSlashTmp: true}
	folders := []string{"/repo/plans"}
	want := map[string]any{
		"writable_roots":         []string{"/srv", "/repo/plans"},
		"network_access":         true,
		"exclude_tmpdir_env_var": true,
		"exclude_slash_tmp":      true,
	}
	if got := b.threadWorkspace(folders); !reflect.DeepEqual(got, want) {
		t.Errorf("workspace %v, want %v", got, want)
	}
	for _, parent := range []string{"custom", ":danger-full-access"} {
		b.parent = parent
		if got := b.threadWorkspace(folders); got != nil {
			t.Errorf("%s got workspace overrides %v", parent, got)
		}
	}
}

func TestThreadConfig(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		flags []string
		want  map[string]any
	}{
		{"nested", []string{"-c", `mcp_servers.x={command="bot-sessions",env={A="1"}}`}, map[string]any{"mcp_servers": map[string]any{"x": map[string]any{"command": "bot-sessions", "env": map[string]any{"A": "1"}}}}},
		{"string fallback", []string{"-c", "model=o3"}, map[string]any{"model": "o3"}},
		{"later wins", []string{"-c", `model="a"`, "--config=model=\"b\"", "-c", "features.x=true", "--disable", "x"}, map[string]any{"model": "b", "features": map[string]any{"x": false}}},
		{"tables merge", []string{"-c", `shell_environment_policy.set.A="1"`, "-c", `shell_environment_policy.set.B="2"`}, map[string]any{"shell_environment_policy": map[string]any{"set": map[string]any{"A": "1", "B": "2"}}}},
		{"dotted project", []string{"-c", `projects={"/w/a.b.c"={trust_level="trusted"}}`}, map[string]any{"projects": map[string]any{"/w/a.b.c": map[string]any{"trust_level": "trusted"}}}},
	} {
		got, err := threadConfig(tc.flags)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: threadConfig = %v, %v, want %v", tc.name, got, err, tc.want)
		}
	}
	if _, err := threadConfig([]string{"-c"}); err == nil {
		t.Error("threadConfig accepted -c without a value")
	}
}

func TestTUIArgs(t *testing.T) {
	t.Parallel()
	argv := []string{"codex", "--approve-for-me", "-c", "tui.terminal_title=[]", "--no-daemon", "--model", "test", "-c", "x=1", "--enable=y", "plan 1"}
	want := []string{"codex", "resume", "--remote", "unix://", "--search", "-c", "tui.terminal_title=[]"}
	if got := tuiArgs("codex", slices.Insert(slices.Clone(argv[1:len(argv)-1]), 0, "--search")); !slices.Equal(got, want) {
		t.Errorf("tuiArgs = %q, want %q", got, want)
	}
	if got := modelOption(argv[1 : len(argv)-1]); got != "test" {
		t.Errorf("modelOption = %q, want test", got)
	}
	if got := modelOption([]string{"-c", "model=x", "-m=o3"}); got != "o3" {
		t.Errorf("modelOption of -m=o3 = %q, want o3", got)
	}
	if got := tuiArgs("codex", []string{"--approve-for-me"}); !slices.Equal(got, want[:4]) {
		t.Errorf("tuiArgs of an unnamed session = %q, want %q", got, want[:4])
	}
	control := embedded([]string{"codex", "--approve-for-me", "plan 1"}, []string{"-c", "x=1"})
	if !slices.Equal(control.Argv, []string{"codex", "-c", "x=1", "--no-daemon", "--approve-for-me", "plan 1"}) || control.Open != nil {
		t.Errorf("embedded = %+v, want --no-daemon and --approve-for-me", control)
	}
}

func TestFirstPrompt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		argv []string
		want string
		ok   bool
	}{
		{[]string{"codex", "--model", "test", "plan 1"}, "plan 1", true},
		{[]string{"codex", "--model", "test"}, "", false},
		{[]string{"codex", "--approve-for-me"}, "", false},
		{[]string{"codex"}, "", false},
	} {
		if got, ok := firstPrompt(tc.argv); got != tc.want || ok != tc.ok {
			t.Errorf("firstPrompt(%q) = %q, %v, want %q, %v", tc.argv, got, ok, tc.want, tc.ok)
		}
	}
}
