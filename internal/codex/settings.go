package codex

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
)

type hook struct {
	Key, EventName, HandlerType, Command, Matcher, Server, Tool string
	StatusMessage                                               string
	Source, SourcePath, CurrentHash, TrustStatus                string
	Async, Enabled, IsManaged                                   bool
	AdditionalContextLimit                                      *int
}

type settings struct {
	Config struct {
		Features map[string]any
		Reviewer string `json:"approvals_reviewer"`
		// Permissions names the permissions profile that the session runs
		// with, such as ":workspace". Codex reads Sandbox and Write only
		// when it is empty.
		Permissions string `json:"default_permissions"`
		Sandbox     string `json:"sandbox_mode"`
		Write       struct {
			Roots   []string `json:"writable_roots"`
			Network bool     `json:"network_access"`
		} `json:"sandbox_workspace_write"`
		Servers map[string]struct {
			Command           string
			Args              []string
			Enabled, Required bool
			Omit              []string `json:"omit_tools_from"`
		} `json:"mcp_servers"`
	}
	Hooks []hook
}

// Inspect the effective layers in the provider's working directory. Starting
// a thread just to inspect hooks would itself run the hooks.
func inspect(dir string, flags []string) (s settings, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, Program, append(slices.Clone(flags), "app-server", "--listen", "stdio://")...)
	cmd.Dir = dir
	cmd.WaitDelay = time.Second
	in, err := cmd.StdinPipe()
	if err != nil {
		return s, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return s, err
	}
	var diagnostic strings.Builder
	cmd.Stderr = &diagnostic
	if err := cmd.Start(); err != nil {
		return s, err
	}
	defer func() {
		in.Close()
		cancel()
		_ = cmd.Wait()
		if err != nil && diagnostic.Len() > 0 {
			err = fmt.Errorf("%w (%s)", err, strings.TrimSpace(diagnostic.String()))
		}
	}()
	enc, dec := json.NewEncoder(in), json.NewDecoder(out)
	call := func(id int, method string, params any, dest any) error {
		if err := enc.Encode(map[string]any{"method": method, "id": id, "params": params}); err != nil {
			return err
		}
		for {
			var r struct {
				ID     int
				Result json.RawMessage
				Error  *struct{ Message string }
			}
			if err := dec.Decode(&r); err != nil {
				return fmt.Errorf("codex %s: %w", method, err)
			}
			if r.ID != id {
				continue
			}
			if r.Error != nil {
				return fmt.Errorf("codex %s: %s", method, r.Error.Message)
			}
			if dest == nil {
				return nil
			}
			return json.Unmarshal(r.Result, dest)
		}
	}
	if err = call(1, "initialize", map[string]any{"clientInfo": map[string]string{"name": "bot-sessions", "version": "1"}, "capabilities": map[string]bool{"experimentalApi": true}}, nil); err != nil {
		return s, err
	}
	if err = enc.Encode(map[string]string{"method": "initialized"}); err != nil {
		return s, err
	}
	if err = call(2, "config/read", map[string]string{"cwd": dir}, &s); err != nil {
		return s, err
	}
	if s.Config.Features["hooks"] == false || s.Config.Features["codex_hooks"] == false {
		return s, errors.New("enable features.hooks to start a Codex session")
	}
	var list struct {
		Data []struct {
			Hooks  []hook
			Errors []json.RawMessage
		}
	}
	if err = call(3, "hooks/list", map[string]any{"cwds": []string{dir}}, &list); err != nil {
		return s, err
	}
	if len(list.Data) != 1 || len(list.Data[0].Errors) != 0 {
		return s, errors.New("couldn't load the worktree's Codex hooks, check /hooks")
	}
	s.Hooks = list.Data[0].Hooks
	return s, nil
}

func quote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func (h hook) active() bool {
	return h.Enabled && (h.IsManaged || h.TrustStatus == "trusted")
}

// A truncated preview cannot replace a complete rule. Keep one eligible
// handler per topic and disable duplicates only for this process.
func missingRules(hooks []hook, rules map[string]string, identify func(string) []string) (map[string]string, []string, error) {
	missing := make(map[string]string)
	for k, v := range rules {
		missing[k] = v
	}
	var disabled []string
	hooks = slices.Clone(hooks)
	slices.SortStableFunc(hooks, func(a, b hook) int {
		if a.IsManaged == b.IsManaged {
			return 0
		}
		if a.IsManaged {
			return -1
		}
		return 1
	})
	for _, h := range hooks {
		if h.EventName != "sessionStart" || !h.active() {
			continue
		}
		calls := identify(h.Command)
		if len(calls) == 0 || !strings.HasPrefix(calls[0], "rules ") {
			continue
		}
		if h.Matcher != "" && h.Matcher != "*" {
			ok, err := regexp.MatchString(h.Matcher, "startup")
			if err != nil {
				return nil, nil, fmt.Errorf("checking Codex hook %s: %w", h.Key, err)
			}
			if !ok {
				continue
			}
		}
		limit, size := 5000, 0
		if h.AdditionalContextLimit != nil {
			limit = *h.AdditionalContextLimit
		}
		keep := true
		for i, call := range calls {
			if rules[call] == "" {
				continue
			}
			text, ok := missing[call]
			size += len(text)
			if h.Async || !ok || slices.Contains(calls[:i], call) || limit != 0 && size > limit {
				keep = false
			}
		}
		if !keep {
			if h.IsManaged {
				return nil, nil, fmt.Errorf("check Codex hook %s, policy prevents loading each rule exactly once", h.Key)
			}
			disabled = append(disabled, quote(h.Key)+"={enabled=false}")
			continue
		}
		for _, call := range calls {
			delete(missing, call)
		}
	}
	return missing, disabled, nil
}

type RequiredHook struct {
	Event, Definition              string
	Command, Server, Tool, Matcher string
	// Status tells apart hooks that share a server and tool, because Codex
	// lists an MCP hook without its input.
	Status string
	// ContextLimit is the hook's additionalContextLimit. Codex drops the
	// limit for events that can't emit additional context.
	ContextLimit *int
}

func (r RequiredHook) handlerType() string {
	if r.Command == "" {
		return "mcpTool"
	}
	return "command"
}

func limitText(limit *int) string {
	if limit == nil {
		return "null"
	}
	return fmt.Sprint(*limit)
}

// diff names the first field that differs, or returns "" when h matches.
func (r RequiredHook) diff(h hook) string {
	wantLimit := limitText(r.ContextLimit)
	switch {
	case h.Source != "sessionFlags":
		return fmt.Sprintf("source is %q instead of \"sessionFlags\"", h.Source)
	case h.SourcePath == "" || !strings.HasPrefix(h.Key, h.SourcePath+":"):
		return fmt.Sprintf("key %q lacks the source path %q", h.Key, h.SourcePath)
	case !strings.EqualFold(h.EventName, r.Event):
		return fmt.Sprintf("event is %q instead of %q", h.EventName, r.Event)
	case h.CurrentHash == "":
		return "hash is empty"
	case h.HandlerType != r.handlerType():
		return fmt.Sprintf("handler type is %q instead of %q", h.HandlerType, r.handlerType())
	case h.Command != r.Command:
		return fmt.Sprintf("command is %q instead of %q", h.Command, r.Command)
	case h.Server != r.Server:
		return fmt.Sprintf("server is %q instead of %q", h.Server, r.Server)
	case h.Tool != r.Tool:
		return fmt.Sprintf("tool is %q instead of %q", h.Tool, r.Tool)
	case h.Matcher != r.Matcher:
		return fmt.Sprintf("matcher is %q instead of %q", h.Matcher, r.Matcher)
	case h.StatusMessage != r.Status:
		return fmt.Sprintf("status message is %q instead of %q", h.StatusMessage, r.Status)
	case !h.Enabled:
		return "enabled is false instead of true"
	case h.Async:
		return "async is true instead of false"
	case limitText(h.AdditionalContextLimit) != wantLimit:
		return fmt.Sprintf("additionalContextLimit is %s instead of %s", limitText(h.AdditionalContextLimit), wantLimit)
	}
	return ""
}

// missing explains why no hook in hooks matches r, from the first hook
// that the session flags added for the same event and handler type.
func (r RequiredHook) missing(hooks []hook) error {
	for _, h := range hooks {
		if h.Source == "sessionFlags" && strings.EqualFold(h.EventName, r.Event) && h.HandlerType == r.handlerType() {
			return fmt.Errorf("couldn't enable the required Codex %s hook: %s", r.Event, r.diff(h))
		}
	}
	return fmt.Errorf("couldn't enable the required Codex %s hook: Codex lists no %s %s hook from the session flags", r.Event, r.Event, r.handlerType())
}

// Only trust definitions introduced by this launch. In particular a
// repository hook with identical text has a different source and key.
func configure(dir string, flags, state []string, required []RequiredHook, read func(string, []string) (settings, error), verify func(settings) error) ([]string, error) {
	// A second override for Stop would replace approval cleanup.
	groups := make(map[string][]string)
	for _, r := range required {
		matcher := ""
		if r.Matcher != "" {
			matcher = "matcher=" + quote(r.Matcher) + ","
		}
		groups[r.Event] = append(groups[r.Event], "{"+matcher+"hooks=["+r.Definition+"]}")
	}
	for _, event := range slices.Sorted(maps.Keys(groups)) {
		flags = append(flags, "-c", "hooks."+event+"=["+strings.Join(groups[event], ",")+"]")
	}
	merged, err := read(dir, flags)
	if err != nil {
		return nil, err
	}
	type identity struct{ key, hash string }
	var ids []identity
	for _, r := range required {
		i := slices.IndexFunc(merged.Hooks, func(h hook) bool { return r.diff(h) == "" })
		if i < 0 {
			return nil, r.missing(merged.Hooks)
		}
		h := merged.Hooks[i]
		ids = append(ids, identity{h.Key, h.CurrentHash})
		state = append(state, quote(h.Key)+"={trusted_hash="+quote(h.CurrentHash)+"}")
	}
	if len(state) > 0 {
		flags = append(flags, "-c", "hooks.state={"+strings.Join(state, ",")+"}")
	}
	final, err := read(dir, flags)
	if err != nil {
		return nil, err
	}
	for i, r := range required {
		if !slices.ContainsFunc(final.Hooks, func(h hook) bool { return r.diff(h) == "" && h.active() && ids[i] == (identity{h.Key, h.CurrentHash}) }) {
			return nil, fmt.Errorf("the required Codex %s hook lacks trust, check /hooks and managed settings", r.Event)
		}
	}
	return flags, verify(final)
}

// ValidateArgs refuses the flags that conflict with the session's hooks and
// approval.
func (Codex) ValidateArgs(args []string) error {
	_, _, err := configFlags(args)
	return err
}

// configFlags returns the options in args that change Codex's settings, and
// apart from them the profile option, such as -p, with its value. Codex's
// app server refuses the profile option. The prompt and ordinary provider
// options stay on the interactive CLI.
func configFlags(args []string) (flags, profile []string, err error) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			break
		}
		if len(arg) > 2 && (strings.HasPrefix(arg, "-c") || strings.HasPrefix(arg, "-p") || strings.HasPrefix(arg, "-C")) && arg[2] != '=' {
			arg = arg[:2] + "=" + arg[2:]
		}
		key, value, inline := strings.Cut(arg, "=")
		switch key {
		case "--dangerously-bypass-hook-trust", "--remote", "--cd", "-C":
			return nil, nil, fmt.Errorf("the Codex option %s conflicts with session hook verification", key)
		case "-c", "--config", "--enable", "--disable", "--profile", "-p":
			option := []string{arg}
			if !inline {
				i++
				if i >= len(args) {
					return nil, nil, fmt.Errorf("%s needs a value", arg)
				}
				value = args[i]
				option = append(option, value)
			}
			if key == "--profile" || key == "-p" {
				profile = append(profile, option...)
			} else {
				flags = append(flags, option...)
			}
			if key == "-c" || key == "--config" {
				field, _, _ := strings.Cut(value, "=")
				switch strings.TrimSpace(strings.Split(field, ".")[0]) {
				case "hooks", "approvals_reviewer", "mcp_servers", "shell_environment_policy":
					return nil, nil, fmt.Errorf("the Codex setting %s conflicts with session approval", field)
				}
			}
		}
	}
	return flags, profile, nil
}

const startupMatcher = `\Astartup\z`

func commandHook(event, matcher, command string) RequiredHook {
	r := RequiredHook{Event: event, Matcher: matcher, Command: command, Definition: `{type="command",command=` + quote(command) + "}"}
	if event != "Stop" {
		zero := 0
		r.ContextLimit = &zero
		r.Definition = `{type="command",command=` + quote(command) + `,additionalContextLimit=0}`
	}
	return r
}

// mcpContextLimit is the most additional context, in approximate tokens,
// that Codex loads whole from an MCP hook. Codex counts four bytes as one
// token, and shows a truncated preview of longer text.
const mcpContextLimit = 10000

// rulesHook loads the text of call, such as "rules tests", through the
// approval server's rules tool. A failure stops the session's start. Each
// rule call gets its own hook, as in Claude Code sessions, which keeps each
// hook under Codex's limit.
func rulesHook(server, call, text string) (RequiredHook, error) {
	if len(text) > 4*mcpContextLimit {
		return RequiredHook{}, fmt.Errorf("bot-sessions %s prints %d bytes, and a Codex hook loads at most %d bytes whole; shorten the rule", call, len(text), 4*mcpContextLimit)
	}
	limit := mcpContextLimit
	status := "Loading bot-sessions " + call
	input := `{cwd="${cwd}",call=` + quote(call) + `,hash=` + quote(ruleHash(text)) + "}"
	return RequiredHook{Event: "SessionStart", Matcher: startupMatcher, Server: server, Tool: "rules", Status: status, ContextLimit: &limit,
		Definition: fmt.Sprintf(`{type="mcp_tool",server=%s,tool="rules",input=%s,statusMessage=%s,additionalContextLimit=%d,onFailure="block"}`, quote(server), input, quote(status), limit)}, nil
}

// Settings adds the session's hooks, rules and approval server to l.Argv,
// and the permissions profile that lets the session write to
// l.DraftFolders.
func (Codex) Settings(l agent.Launch) ([]string, error) {
	turn := ""
	if l.Step != nil && !l.InPlace {
		turn = HookProgram(l.Self) + " session-hook --codex"
	}
	argv, err := sessionFlags(l.Worktree, l.Self, l.Endpoint, turn, l.Argv, l.Rules, l.RuleCalls, l.Identify, l.DraftFolders)
	if errors.Is(err, agent.ErrAccess) {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("loading Codex session hooks: %w", err)
	}
	return argv, nil
}

// permissionFlags returns the -c flags that define the permissions profile
// name and select it. The profile extends base's sandbox, and lets the
// session write to folders. profile names the permissions profile that the
// session runs with. A read-only or full-access base keeps its own profile,
// without flags.
func permissionFlags(name string, base settings, folders []string) (flags []string, profile string) {
	c := base.Config
	parent, writable, network := c.Permissions, folders, false
	switch {
	case parent == ":read-only" || parent == "" && c.Sandbox == "read-only":
		return nil, ":read-only"
	case parent == ":danger-full-access" || parent == "" && c.Sandbox == "danger-full-access":
		return nil, ":danger-full-access"
	case parent == "":
		// Codex ignores sandbox_workspace_write under default_permissions,
		// so the profile copies it.
		parent = ":workspace"
		writable = append(slices.Clone(c.Write.Roots), folders...)
		network = c.Write.Network
	}
	entries := make([]string, len(writable))
	for i, folder := range writable {
		entries[i] = quote(folder) + `="write"`
	}
	key := "permissions." + name
	flags = []string{"-c", key + ".extends=" + quote(parent), "-c", key + ".filesystem={" + strings.Join(entries, ",") + "}"}
	if network {
		flags = append(flags, "-c", key+".network.enabled=true")
	}
	return append(flags, "-c", "default_permissions="+quote(name)), name
}

// probe runs a shell command that creates a file in each folder and removes
// it, through Codex's sandbox with flags, the maintainer's profile option
// own and the permissions profile. An error wraps agent.ErrAccess.
func probe(dir string, flags, own []string, profile string, folders []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for _, folder := range folders {
		args := slices.Concat([]string{"sandbox"}, flags, own, []string{"-P", profile, "-C", dir, "--include-managed-config", "--"}, probeCommand(folder, "bot-sessions-check-"+strings.ToLower(rand.Text()[:10])))
		cmd := exec.CommandContext(ctx, Program, args...)
		cmd.Dir = dir
		cmd.WaitDelay = time.Second
		out, err := cmd.CombinedOutput()
		if err != nil {
			output := strings.TrimSpace(string(out))
			if output == "" {
				output = err.Error()
			}
			return fmt.Errorf("%w: a shell command that creates a file in %s failed in Codex's sandbox with the permissions profile %s: %s", agent.ErrAccess, folder, profile, output)
		}
	}
	return nil
}

// probeCommand is the argv that creates the file name in folder and removes
// it. The create fails when the file exists, which leaves any file already
// there as it is. Both commands work in PowerShell's Constrained Language
// Mode, which Codex's Windows sandbox applies.
func probeCommand(folder, name string) []string {
	path := filepath.Join(folder, name)
	if runtime.GOOS == "windows" {
		quoted := "'" + powershellQuotes.Replace(path) + "'"
		return []string{"powershell.exe", "-NoProfile", "-Command", "New-Item -ItemType File -Path " + quoted + " -ErrorAction Stop | Out-Null; Remove-Item -LiteralPath " + quoted + " -ErrorAction Stop"}
	}
	return []string{"/bin/sh", "-c", `set -C && : > "$1" && rm -f "$1"`, "sh", path}
}

// sessionFlags returns argv with the session's flags. When folders lists
// draft folders, the flags select a permissions profile that lets the
// session write to them.
func sessionFlags(dir, self, endpoint, turn string, argv []string, rules map[string]string, calls []string, identify func(string) []string, folders []string) ([]string, error) {
	flags, own, err := configFlags(argv[1:])
	if err != nil {
		return nil, err
	}
	base, err := inspect(dir, flags)
	if err != nil {
		return nil, err
	}
	missing, state, err := missingRules(base.Hooks, rules, identify)
	if err != nil {
		return nil, err
	}
	n := len(flags)
	name := "bot_sessions_" + rand.Text()[:10]
	var permissions []string
	var profile string
	if len(folders) > 0 {
		permissions, profile = permissionFlags(name, base, folders)
		flags = append(flags, permissions...)
	}
	flags = append(flags, "-c", "mcp_servers."+name+`={command=`+quote(self)+`,args=["approval","serve",`+quote(endpoint)+`],enabled=true,required=true,startup_readiness="connection",omit_tools_from=["direct","deferred","code_mode"]}`)
	required := approvalHooks(name)
	if turn != "" {
		required = append(required, commandHook("UserPromptSubmit", "", turn), commandHook("Stop", "", turn))
	}
	for _, call := range calls {
		if text := missing[call]; text != "" {
			r, err := rulesHook(name, call, text)
			if err != nil {
				return nil, err
			}
			required = append(required, r)
		}
	}
	flags, err = configure(dir, flags, state, required, inspect, func(final settings) error {
		if err := checkReviewer(final.Config.Reviewer); err != nil {
			return err
		}
		if len(permissions) > 0 && final.Config.Permissions != name {
			return fmt.Errorf("default_permissions is %q instead of the profile that lets the session save its drafts, check managed settings", final.Config.Permissions)
		}
		server := final.Config.Servers[name]
		if !server.Enabled || !server.Required || server.Command != self || !slices.Equal(server.Args, []string{"approval", "serve", endpoint}) || !slices.Contains(server.Omit, "direct") || !slices.Contains(server.Omit, "deferred") || !slices.Contains(server.Omit, "code_mode") {
			return errors.New("couldn't enable the private approval server, check managed MCP settings")
		}
		remaining, duplicates, err := missingRules(final.Hooks, rules, identify)
		if err != nil {
			return err
		}
		if len(duplicates) > 0 || !maps.Equal(remaining, missing) {
			return errors.New("the enabled Codex rule hooks changed, check /hooks for conflicts")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(folders) > 0 {
		if err := probe(dir, flags, own, profile, folders); err != nil {
			return nil, err
		}
	}
	added := flags[n:]
	// Codex runs in embedded mode under -c overrides. --no-daemon asks for
	// it, so Codex skips the warning about the shared background server.
	if !slices.Contains(argv[1:], "--no-daemon") {
		added = append(added, "--no-daemon")
	}
	return slices.Insert(argv, 1, added...), nil
}

// checkReviewer refuses a reviewer other than the maintainer. Codex reports
// an unset approvals_reviewer as empty, and its default sends approvals to
// the user.
func checkReviewer(reviewer string) error {
	if reviewer == "" || reviewer == "user" {
		return nil
	}
	return fmt.Errorf("approvals_reviewer is %q, and Codex sends approvals to it; set approvals_reviewer = \"user\" in config.toml, or remove the setting, and check managed settings", reviewer)
}
