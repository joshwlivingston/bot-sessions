package codex

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/joshwlivingston/bot-sessions/internal/agent"
	"github.com/joshwlivingston/bot-sessions/internal/runner"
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
		// Permissions names the permissions profile that the session runs
		// with, such as ":workspace".
		Permissions string `json:"default_permissions"`
		Servers     map[string]struct {
			Command           string
			Args              []string
			Enabled, Required bool
			// ApprovalMode is approve when Codex runs the server's tools
			// without its own prompt.
			ApprovalMode string `json:"default_tools_approval_mode"`
		} `json:"mcp_servers"`
	}
	// Layers lists Codex's config layers, highest first.
	Layers []layer
	Hooks  []hook
}

type layerName struct {
	Type, File string
	// DotCodexFolder is a project layer's .codex folder.
	DotCodexFolder string
}

type layer struct {
	Name layerName
	// DisabledReason is set when Codex skips the layer, such as the
	// .codex folder of an untrusted project.
	DisabledReason string
	Config         sandboxLayer
}

// sandboxLayer holds the keys of one config layer that decide the session's
// sandbox. A nil pointer marks an unset key.
type sandboxLayer struct {
	// Type is the layer's type, such as "user" or "sessionFlags", and File
	// is its config file, or "" without one.
	Type string `json:"-" toml:"-"`
	File string `json:"-" toml:"-"`

	Permissions *string `json:"default_permissions" toml:"default_permissions"`
	Sandbox     *string `json:"sandbox_mode" toml:"sandbox_mode"`
	Write       struct {
		Roots           *[]string `json:"writable_roots" toml:"writable_roots"`
		Network         *bool     `json:"network_access" toml:"network_access"`
		ExcludeTmp      *bool     `json:"exclude_tmpdir_env_var" toml:"exclude_tmpdir_env_var"`
		ExcludeSlashTmp *bool     `json:"exclude_slash_tmp" toml:"exclude_slash_tmp"`
	} `json:"sandbox_workspace_write" toml:"sandbox_workspace_write"`
	Projects map[string]struct {
		Trust *string `json:"trust_level" toml:"trust_level"`
	} `json:"projects" toml:"projects"`
	Windows struct {
		Sandbox *string `json:"sandbox" toml:"sandbox"`
	} `json:"windows" toml:"windows"`
	// Features holds the layer's feature flags, which hooksOff reads to
	// name the file that turns hooks off. A profile can't change hooks.
	Features map[string]any `json:"features" toml:"-"`
}

// Inspect the effective layers in the agent's working directory. Starting
// a thread just to inspect hooks would itself run the hooks.
func inspect(dir string, flags []string) (s settings, err error) {
	err = withAppServer(dir, flags, func(a *appServer) error {
		if err := a.call("config/read", map[string]any{"cwd": dir, "includeLayers": true}, &s); err != nil {
			return err
		}
		if s.Config.Features["hooks"] == false || s.Config.Features["codex_hooks"] == false {
			return errors.New("enable features.hooks to start a Codex session")
		}
		var list struct {
			Data []struct {
				Hooks  []hook
				Errors []json.RawMessage
			}
		}
		if err := a.call("hooks/list", map[string]any{"cwds": []string{dir}}, &list); err != nil {
			return err
		}
		if len(list.Data) != 1 || len(list.Data[0].Errors) != 0 {
			return errors.New("couldn't load the worktree's Codex hooks, check /hooks")
		}
		s.Hooks = list.Data[0].Hooks
		return nil
	})
	return s, err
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

// missing explains why no hook in hooks matches r, from the hook that the
// session flags added for the same event and handler type. The rules hooks
// share both, so a hook with r's status message, server and tool comes
// first.
func (r RequiredHook) missing(hooks []hook) error {
	same := func(h hook) bool {
		return h.Source == "sessionFlags" && strings.EqualFold(h.EventName, r.Event) && h.HandlerType == r.handlerType()
	}
	i := slices.IndexFunc(hooks, func(h hook) bool {
		return same(h) && h.StatusMessage == r.Status && h.Server == r.Server && h.Tool == r.Tool
	})
	if i < 0 {
		i = slices.IndexFunc(hooks, same)
	}
	if i >= 0 {
		return fmt.Errorf("couldn't enable the required Codex %s hook: %s", r.Event, r.diff(hooks[i]))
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
	_, err := configFlags(args)
	return err
}

// options holds the options in a Codex command line that decide the
// session's settings.
type options struct {
	// flags lists the options that change Codex's settings, with their
	// values.
	flags []string
	// profile holds the profile option, such as -p, with its value.
	// Codex's app server refuses it.
	profile []string
}

// approveForMe lists the overrides that Codex CLI expands --approve-for-me
// into, besides approvals_reviewer, which Codex deprecates as a -c
// override. The app server lacks the flag, and reads the session's sandbox
// from these overrides instead. Codex adds them to the -c overrides, as
// SharedCliOptions.take_auto_review_config_overrides in
// codex-rs/utils/cli/src/shared_options.rs shows, so the session's
// default_permissions still wins over their sandbox_mode, as it does over
// any sandbox_mode. Codex adds them after the command line's own -c
// options, so a -c option for either key would read differently here than
// in the session, and configFlags refuses it.
var approveForMe = []string{"-c", `sandbox_mode="workspace-write"`, "-c", `approval_policy="on-request"`}

// configFlags returns the options in args that change Codex's settings. The
// prompt and ordinary agent options stay on the interactive CLI.
func configFlags(args []string) (o options, err error) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			break
		}
		if len(arg) > 2 && slices.Contains([]string{"-c", "-p", "-C", "-s", "-a"}, arg[:2]) && arg[2] != '=' {
			arg = arg[:2] + "=" + arg[2:]
		}
		key, value, inline := strings.Cut(arg, "=")
		switch key {
		case "--approve-for-me":
			o.flags = append(o.flags, approveForMe...)
		case "-s", "--sandbox", "-a", "--ask-for-approval", "--dangerously-bypass-approvals-and-sandbox", "--yolo":
			return options{}, fmt.Errorf("the Codex option %s conflicts with --approve-for-me, which every bot-sessions Codex session starts with", key)
		case "--dangerously-bypass-hook-trust", "--remote", "--cd", "-C":
			return options{}, fmt.Errorf("the Codex option %s conflicts with session hook verification", key)
		case "-c", "--config", "--enable", "--disable", "--profile", "-p":
			option := []string{arg}
			if !inline {
				i++
				if i >= len(args) {
					return options{}, fmt.Errorf("%s needs a value", arg)
				}
				value = args[i]
				option = append(option, value)
			}
			switch key {
			case "--profile", "-p":
				o.profile = append(o.profile, option...)
			default:
				o.flags = append(o.flags, option...)
			}
			if key == "-c" || key == "--config" {
				field, _, _ := strings.Cut(value, "=")
				switch strings.TrimSpace(strings.Split(field, ".")[0]) {
				case "hooks", "approvals_reviewer", "mcp_servers", "shell_environment_policy":
					return options{}, fmt.Errorf("the Codex setting %s conflicts with session approval", field)
				case "sandbox_mode", "approval_policy":
					return options{}, fmt.Errorf("the Codex setting %s conflicts with --approve-for-me, which every bot-sessions Codex session starts with", field)
				}
			}
		}
	}
	return o, nil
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

// RulesSeparator joins the texts of the rule calls that one hook loads.
const RulesSeparator = "\n\n"

// rulesHook loads the texts of calls, such as "rules tests", through the
// approval server's rules tool, as part of parts. A failure stops the
// session's start.
func rulesHook(server string, part, parts int, calls, texts []string) RequiredHook {
	limit := mcpContextLimit
	// Codex lists an MCP hook without its input, so each part needs its own
	// status message.
	status := "Loading bot-sessions rules"
	if parts > 1 {
		status = fmt.Sprintf("Loading bot-sessions rules, part %d of %d", part, parts)
	}
	quoted := make([]string, len(calls))
	for i, call := range calls {
		quoted[i] = quote(call)
	}
	input := `{cwd="${cwd}",calls=[` + strings.Join(quoted, ",") + `],hash=` + quote(RuleHash(strings.Join(texts, RulesSeparator))) + "}"
	return RequiredHook{Event: "SessionStart", Matcher: startupMatcher, Server: server, Tool: "rules", Status: status, ContextLimit: &limit,
		Definition: fmt.Sprintf(`{type="mcp_tool",server=%s,tool="rules",input=%s,statusMessage=%s,additionalContextLimit=%d,onFailure="block"}`, quote(server), input, quote(status), limit)}
}

// rulesHooks loads the text of each call in missing, in calls order, through
// as few hooks as Codex loads whole. Each hook adds two long flags to every
// Codex command line, which cmd.exe limits to 8191 characters.
func rulesHooks(server string, calls []string, missing map[string]string) ([]RequiredHook, error) {
	type pack struct{ calls, texts []string }
	var packs []pack
	size := 0
	for _, call := range calls {
		text := missing[call]
		if text == "" {
			continue
		}
		if len(text) > 4*mcpContextLimit {
			return nil, fmt.Errorf("bot-sessions %s prints %d bytes, and a Codex hook loads at most %d bytes whole; shorten the rule", call, len(text), 4*mcpContextLimit)
		}
		if len(packs) == 0 || size+len(RulesSeparator)+len(text) > 4*mcpContextLimit {
			packs = append(packs, pack{})
			size = len(text)
		} else {
			size += len(RulesSeparator) + len(text)
		}
		p := &packs[len(packs)-1]
		p.calls, p.texts = append(p.calls, call), append(p.texts, text)
	}
	hooks := make([]RequiredHook, len(packs))
	for i, p := range packs {
		hooks[i] = rulesHook(server, i+1, len(packs), p.calls, p.texts)
	}
	return hooks, nil
}

// Settings adds the session's hooks, rules and approval server to l.Argv,
// and the permissions profile that lets the session write to
// l.DraftFolders. A session with a step runs its thread in Codex's shared
// background server with remote control on, which sends the run tool's
// form to each paired device. A profile option fails such a session,
// because Codex's app server refuses one. A session without a step, and a
// session in a folder that bot-sessions didn't create, run Codex embedded.
func (Codex) Settings(l agent.Launch) (agent.Start, error) {
	shared := l.Step != nil && !l.InPlace
	if shared {
		if o, err := configFlags(l.Argv[1:]); err == nil && len(o.profile) > 0 {
			option, _, _ := strings.Cut(o.profile[0], "=")
			return agent.Start{}, fmt.Errorf("the Codex option %s conflicts with remote control, which every bot-sessions Codex session with a step runs, because Codex's app server refuses a profile", option)
		}
		if _, ok := firstPrompt(l.Argv); !ok && l.Resume == "" {
			return agent.Start{}, errors.New("a Codex session with a step needs a first prompt, because Codex can't resume a thread before its first message")
		}
	}
	turn, project := promptHooks(runtime.GOOS, l)
	// The wrapper process runs one session, and the probe and Codex inherit
	// its environment, so both see the changed TEMP and TMP. The user and
	// machine variables stay as they are. A thread in the shared server gets
	// the session's TEMP and TMP too, because the server keeps the TEMP of
	// the process that started it, which the sandbox may fail to grant.
	folders, changed := tempFolders(l.DraftFolders)
	for name, folder := range changed {
		if err := os.Setenv(name, folder); err != nil {
			return agent.Start{}, err
		}
	}
	var vars map[string]string
	if shared {
		vars = sessionVars(l)
		for _, name := range []string{"TEMP", "TMP"} {
			if v := os.Getenv(name); v != "" {
				vars[name] = v
			}
		}
	}
	set, err := sessionFlags(l.Worktree, l.Root, l.Self, l.Endpoint, turn, project, l.Argv, l.Rules, l.RuleCalls, l.Identify, folders, vars)
	if errors.Is(err, agent.ErrAccess) {
		return agent.Start{}, err
	}
	if err != nil {
		return agent.Start{}, fmt.Errorf("loading Codex session hooks: %w", err)
	}
	if !shared {
		return embedded(l.Argv, set.added), nil
	}
	// thread/start would write the worktree's trust to the user's
	// config.toml.
	if !set.trusted {
		return agent.Start{}, fmt.Errorf("Codex trusts neither %s nor its main worktree %s; trust %s in Codex first", l.Worktree, l.Root, l.Root)
	}
	return sharedStart(l, set)
}

// promptHooks returns the commands of the session's turn hook and project
// hook on goos, with "" for a hook that the session lacks. A thread in
// Codex's shared server records its turns, and gets its project from
// thread/start. Embedded Codex starts its own threads, so the project hook
// assigns each one.
func promptHooks(goos string, l agent.Launch) (turn, project string) {
	if l.Step != nil && !l.InPlace {
		return turnHook(goos, l.Self, l.Worktree), ""
	}
	return "", projectHook(goos, l.Self, l.Root)
}

// embedded returns the command line that runs Codex alone, with added, the
// session's flags, inserted into argv.
func embedded(argv, added []string) agent.Start {
	// --no-daemon asks for embedded mode, which Codex runs under -c
	// overrides anyway, so Codex skips the warning about the shared
	// background server.
	if !slices.Contains(argv[1:], "--no-daemon") {
		added = append(slices.Clip(added), "--no-daemon")
	}
	return agent.Start{Argv: slices.Insert(slices.Clone(argv), 1, added...)}
}

// tempFolders returns folders with each folder that TEMP or TMP names
// replaced by the folder that sessionTemp picks for that variable, and the
// variables that a session changes. It leaves the environment as it is.
func tempFolders(folders []string) ([]string, map[string]string) {
	folders = slices.Clone(folders)
	changed := sessionTemp(os.Getenv, CanGrant, userTemp)
	for name, folder := range changed {
		for i, f := range folders {
			if samePath(f, os.Getenv(name), runtime.GOOS) {
				folders[i] = folder
			}
		}
	}
	return folders, changed
}

// CheckSandbox runs the checks that a session in dir, with root as the main
// worktree, runs before it writes its drafts to folders, without starting
// the session. It checks Codex's config files, and leaves out the options of
// a Codex command line, such as -s and -p. It reads Codex's settings through
// the app server and writes no config file. The test file's command gets the
// TEMP and TMP that a session runs with. An error that keeps the session from
// saving its drafts is an *agent.AccessError. checked lists the folders that
// the check tested: folders, with a folder that TEMP or TMP names replaced by
// the folder that a session writes to instead.
func CheckSandbox(dir, root string, folders []string) (checked []string, err error) {
	checked, changed := tempFolders(folders)
	return checked, checkSandbox(dir, root, checked, runtime.GOOS, inspect, func(dir string, flags, own []string, profile string, folders []string, file string) error {
		return probe(dir, flags, own, profile, folders, file, changed)
	})
}

func checkSandbox(dir, root string, folders []string, goos string, read func(string, []string) (settings, error), probe func(dir string, flags, own []string, profile string, folders []string, file string) error) error {
	current, err := read(dir, approveForMe)
	if err != nil {
		return err
	}
	layers, err := sandboxLayers(current.Layers, "")
	if err != nil {
		return err
	}
	b, err := sandboxBase(layers, dir, root, goos)
	if err != nil {
		return err
	}
	if b.access != nil {
		return b.access
	}
	const name = "bot_sessions_check"
	permissions, profile := permissionFlags(name, b, folders)
	flags := slices.Concat(approveForMe, permissions)
	if len(permissions) > 0 {
		final, err := read(dir, flags)
		if err != nil {
			return err
		}
		if final.Config.Permissions != name {
			return replaced(final.Layers, name)
		}
	}
	return probe(dir, flags, nil, profile, folders, userFile(layers))
}

// base is the sandbox that Codex would run the session with, before the
// permissions profile that lets the session write its drafts.
type base struct {
	// parent is the permissions profile that the session's profile
	// extends, such as ":workspace", ":read-only" or ":danger-full-access".
	parent string
	// access explains why the session runs read-only, or is nil.
	access *agent.AccessError
	// The sandbox_workspace_write keys, which a parent from a legacy
	// workspace-write sandbox copies.
	roots                                []string
	network, excludeTmp, excludeSlashTmp bool
}

// first returns the value of the first layer in layers, highest first, that
// sets a key, and that layer, or nil when every layer leaves it unset.
func first[T any](layers []sandboxLayer, key func(sandboxLayer) *T) (*T, sandboxLayer) {
	for _, l := range layers {
		if v := key(l); v != nil {
			return v, l
		}
	}
	return nil, sandboxLayer{}
}

// readOnly is the access error for the layer l that sets key to read-only.
// fix is the change to the config file.
func readOnly(l sandboxLayer, key, fix string) *agent.AccessError {
	switch {
	case l.Type == "sessionFlags":
		return &agent.AccessError{Cause: "Codex starts the session read-only because of a -c flag.", Fix: "Remove the -c flag that sets " + key + " from the Codex command."}
	case l.File == "":
		return &agent.AccessError{Cause: "A device policy sets " + key + " to read-only.", Fix: "Ask the administrator who manages it."}
	}
	if l.Type == "system" || l.Type == "legacyManagedConfigTomlFromFile" {
		fix += " If you can't edit the file, ask the administrator who manages it."
	}
	return &agent.AccessError{Cause: "Codex starts the session read-only because of " + key + ".", File: l.File, Fix: fix}
}

// userFile returns the user layer's file in layers, or the config.toml
// that Codex reads from CODEX_HOME or ~/.codex.
func userFile(layers []sandboxLayer) string {
	for _, l := range layers {
		if l.Type == "user" && l.File != "" {
			return l.File
		}
	}
	home := os.Getenv("CODEX_HOME")
	if home == "" {
		dir, _ := os.UserHomeDir()
		home = filepath.Join(dir, ".codex")
	}
	return filepath.Join(home, "config.toml")
}

// sandboxBase resolves the session's sandbox from the config layers,
// highest first, and the project trust of worktree and root, the main
// worktree, as Codex does on goos.
func sandboxBase(layers []sandboxLayer, worktree, root, goos string) (base, error) {
	var mode, source string
	var access *agent.AccessError
	if p, l := first(layers, func(l sandboxLayer) *string { return l.Permissions }); p != nil {
		if *p == ":read-only" {
			return base{parent: *p, access: readOnly(l, "default_permissions", `Set default_permissions = ":workspace", or remove the line.`)}, nil
		}
		return base{parent: *p}, nil
	}
	if m, l := first(layers, func(l sandboxLayer) *string { return l.Sandbox }); m != nil {
		mode, source = *m, "sandbox_mode = "+quote(*m)
		access = readOnly(l, "sandbox_mode", `Set sandbox_mode = "workspace-write".`)
	} else if folder := trusted(layers, goos, worktree, root); folder != "" {
		mode, source = "workspace-write", "the trust_level for "+folder
	} else {
		return base{parent: ":read-only", access: &agent.AccessError{Cause: "Codex runs an untrusted project read-only.", File: userFile(layers), Fix: "Add these lines:\n  [projects.'" + root + "']\n  trust_level = \"trusted\""}}, nil
	}
	switch mode {
	case "read-only":
		return base{parent: ":read-only", access: access}, nil
	case "danger-full-access":
		return base{parent: ":danger-full-access"}, nil
	case "workspace-write":
	default:
		return base{}, fmt.Errorf("Codex lacks the sandbox mode %q from %s", mode, source)
	}
	if v, _ := first(layers, func(l sandboxLayer) *string { return l.Windows.Sandbox }); goos == "windows" && v == nil {
		return base{parent: ":read-only", access: &agent.AccessError{Cause: "Codex runs this project read-only on Windows until windows.sandbox is set.", File: userFile(layers), Fix: "Add these lines:\n  [windows]\n  sandbox = \"elevated\""}}, nil
	}
	b := base{parent: ":workspace"}
	if r, _ := first(layers, func(l sandboxLayer) *[]string { return l.Write.Roots }); r != nil {
		b.roots = *r
	}
	for _, k := range []struct {
		value *bool
		key   func(sandboxLayer) *bool
	}{
		{&b.network, func(l sandboxLayer) *bool { return l.Write.Network }},
		{&b.excludeTmp, func(l sandboxLayer) *bool { return l.Write.ExcludeTmp }},
		{&b.excludeSlashTmp, func(l sandboxLayer) *bool { return l.Write.ExcludeSlashTmp }},
	} {
		if v, _ := first(layers, k.key); v != nil {
			*k.value = *v
		}
	}
	return b, nil
}

// readProfile reads the layer of the Codex profile name, which -p selects,
// from its file next to userFile, the user's config.toml. A missing file is
// an empty layer. The file can't change the session's hooks or approval.
func readProfile(userFile, name string) (sandboxLayer, error) {
	path := filepath.Join(filepath.Dir(userFile), name+".config.toml")
	l := sandboxLayer{Type: "profile", File: path}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return l, err
	}
	var raw map[string]any
	if _, err := toml.Decode(string(data), &raw); err != nil {
		return l, fmt.Errorf("reading the Codex profile %s: %w", path, err)
	}
	for _, key := range []string{"hooks", "approvals_reviewer", "mcp_servers", "shell_environment_policy"} {
		if _, ok := raw[key]; ok {
			return l, fmt.Errorf("the Codex setting %s in %s conflicts with session approval", key, path)
		}
	}
	features, _ := raw["features"].(map[string]any)
	for _, key := range []string{"hooks", "codex_hooks"} {
		if features[key] == false {
			return l, fmt.Errorf("features.%s is false in %s; enable features.hooks to start a Codex session", key, path)
		}
	}
	if _, err := toml.Decode(string(data), &l); err != nil {
		return l, fmt.Errorf("reading the Codex profile %s: %w", path, err)
	}
	return l, nil
}

// sandboxLayers returns the enabled layers' sandbox keys, highest first,
// with the layer of the profile name just above the user layer.
func sandboxLayers(layers []layer, profile string) ([]sandboxLayer, error) {
	var keys []sandboxLayer
	for _, l := range layers {
		if l.DisabledReason != "" {
			continue
		}
		if l.Name.Type == "user" && profile != "" {
			p, err := readProfile(l.Name.File, profile)
			if err != nil {
				return nil, err
			}
			keys = append(keys, p)
		}
		c := l.Config
		c.Type, c.File = l.Name.Type, l.Name.File
		if l.Name.DotCodexFolder != "" {
			c.File = filepath.Join(l.Name.DotCodexFolder, "config.toml")
		}
		keys = append(keys, c)
	}
	return keys, nil
}

// replaced is the access error for final, whose default_permissions
// replaces the session's permissions profile name.
func replaced(final []layer, name string) *agent.AccessError {
	layers, _ := sandboxLayers(final, "")
	p, l := first(layers, func(l sandboxLayer) *string { return l.Permissions })
	if p == nil || *p == name || l.File == "" {
		return &agent.AccessError{Cause: "A device policy replaces the session's permissions profile.", Fix: "Ask the administrator who manages it."}
	}
	return &agent.AccessError{Cause: "A managed config replaces the session's permissions profile.", File: l.File, Fix: "Remove default_permissions from the file, or ask the administrator who manages it."}
}

// profileName returns the profile that the profile option own, such as
// ["-p", "mine"] or ["--profile=mine"], selects, or "" without one.
func profileName(own []string) string {
	if len(own) == 0 {
		return ""
	}
	last := own[len(own)-1]
	if _, value, ok := strings.Cut(last, "="); ok && strings.HasPrefix(last, "-") {
		return value
	}
	return last
}

// trusted returns the first of folders that a layer sets a trust_level
// for, or "". Codex trusts a project for either trust_level.
func trusted(layers []sandboxLayer, goos string, folders ...string) string {
	for _, folder := range folders {
		for _, l := range layers {
			for key, p := range l.Projects {
				if p.Trust != nil && samePath(key, folder, goos) {
					return folder
				}
			}
		}
	}
	return ""
}

func samePath(a, b, goos string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if goos == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// permissionFlags returns the -c flags that define the permissions profile
// name and select it. The profile extends b's parent, and lets the session
// write to folders. profile names the permissions profile that the session
// runs with. A full-access base keeps its own profile, without flags.
func permissionFlags(name string, b base, folders []string) (flags []string, profile string) {
	if b.parent == ":danger-full-access" {
		return nil, b.parent
	}
	// Codex ignores sandbox_workspace_write under default_permissions, so
	// the profile copies it.
	entries := make([]string, 0, len(b.roots)+len(folders)+2)
	for _, folder := range append(slices.Clone(b.roots), folders...) {
		entries = append(entries, quote(folder)+`="write"`)
	}
	if b.excludeTmp {
		entries = append(entries, `":tmpdir"="read"`)
	}
	if b.excludeSlashTmp {
		entries = append(entries, `":slash_tmp"="read"`)
	}
	key := "permissions." + name
	flags = []string{"-c", key + ".extends=" + quote(b.parent), "-c", key + ".filesystem={" + strings.Join(entries, ",") + "}"}
	if b.network {
		flags = append(flags, "-c", key+".network.enabled=true")
	}
	return append(flags, "-c", "default_permissions="+quote(name)), name
}

// probe runs a shell command that creates a file in each folder and removes
// it, through Codex's sandbox with flags, the maintainer's profile option
// own and the permissions profile. env maps each variable that the command
// gets in place of the process's own. An error is an *agent.AccessError.
// When Codex reports that its sandbox runtime is unavailable, the error names
// that cause and Codex's output. Every other failure names a refused test
// file and file, the user's config file.
func probe(dir string, flags, own []string, profile string, folders []string, file string, env map[string]string) error {
	fix := "Check the [permissions] tables in the file, then retry."
	if runtime.GOOS == "windows" {
		fix = "Check windows.sandbox and the [permissions] tables in the file, then retry."
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for _, folder := range folders {
		argv := slices.Concat([]string{Program, "sandbox"}, flags, own, []string{"-P", profile, "-C", dir, "--include-managed-config", "--"}, probeCommand(folder, "bot-sessions-check-"+strings.ToLower(rand.Text()[:10])))
		cmd := command(ctx, argv)
		cmd.Dir = dir
		cmd.WaitDelay = time.Second
		if len(env) > 0 {
			cmd.Env = os.Environ()
			for name, value := range env {
				cmd.Env = append(cmd.Env, name+"="+value)
			}
		}
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		tree, err := runner.StartTree(cmd)
		if err == nil {
			err = cmd.Wait()
			// A refused probe can leave Codex's sandbox setup helper
			// running in dir, which keeps the worktree from being removed.
			// A passing probe's processes finish the setup that the
			// session uses.
			if err != nil {
				_ = tree.End()
			} else {
				tree.Close()
			}
		}
		if err != nil {
			output := strings.TrimSpace(out.String())
			if output == "" {
				output = err.Error()
			}
			if strings.Contains(output, "app runtime provisioning service is unavailable") {
				return &agent.AccessError{Cause: "Codex's Windows sandbox runtime is unavailable.", Output: output}
			}
			return &agent.AccessError{Cause: "Codex's sandbox refused a test file in " + folder + ".", File: file, Fix: fix, Output: output}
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

// flagSet holds a session's Codex flags.
type flagSet struct {
	// own lists the options in the command line that change Codex's
	// settings, and added the session's flags.
	own, added []string
	workspace  map[string]any
	// trust is the flag that trusts the worktree when Codex trusts only the
	// main worktree, or nil.
	trust []string
	// trusted reports whether Codex trusts the worktree or the main
	// worktree.
	trusted bool
}

// sessionFlags returns the session's flags in dir, with root as the main
// worktree. When folders lists draft folders, the flags select a
// permissions profile that lets the session write to them. vars holds the
// session's variables, which the approval server and the shell commands of
// a thread in a shared server get from the flags. turn and project, when
// set, are the commands of the turn hook and the project hook.
func sessionFlags(dir, root, self, endpoint, turn, project string, argv []string, rules map[string]string, calls []string, identify func(string) []string, folders []string, vars map[string]string) (flagSet, error) {
	var none flagSet
	o, err := configFlags(argv[1:])
	if err != nil {
		return none, err
	}
	flags, profileFlags := o.flags, o.profile
	current, err := inspect(dir, flags)
	if err != nil {
		return none, err
	}
	missing, state, err := missingRules(current.Hooks, rules, identify)
	if err != nil {
		return none, err
	}
	n := len(flags)
	off, repoState, err := disableRepoApproval(current)
	if err != nil {
		return none, err
	}
	flags, state = append(flags, off...), append(state, repoState...)
	name := "bot_sessions_" + rand.Text()[:10]
	var permissions []string
	var workspace map[string]any
	permissionStart := len(flags)
	var profile string
	layers, err := sandboxLayers(current.Layers, profileName(profileFlags))
	if err != nil {
		return none, err
	}
	// Embedded Codex treats a linked worktree as part of its trusted main
	// worktree, and a thread in a shared server asks to trust the folder
	// itself.
	var trust []string
	folder := trusted(layers, runtime.GOOS, dir, root)
	if folder != "" && !samePath(folder, dir, runtime.GOOS) {
		trust = []string{"-c", "projects={" + quote(dir) + `={trust_level="trusted"}}`}
	}
	if len(folders) > 0 {
		b, err := sandboxBase(layers, dir, root, runtime.GOOS)
		if err != nil {
			return none, err
		}
		if b.access != nil {
			return none, b.access
		}
		permissions, profile = permissionFlags(name, b, folders)
		if turn != "" && current.Config.Permissions == "" {
			workspace = b.threadWorkspace(folders)
		}
		flags = append(flags, permissions...)
	}
	env := ""
	for _, k := range slices.Sorted(maps.Keys(vars)) {
		env += "," + k + "=" + quote(vars[k])
		flags = append(flags, "-c", "shell_environment_policy.set."+k+"="+quote(vars[k]))
	}
	if env != "" {
		env = ",env={" + env[1:] + "}"
	}
	const githubEnv = `,env_vars=["GH_TOKEN","GH_ENTERPRISE_TOKEN","GH_CONFIG_DIR","BOT_SESSIONS_GH_TOKEN"]`
	flags = append(flags, "-c", "mcp_servers."+name+`={command=`+quote(self)+`,args=["approval","serve",`+quote(endpoint)+`],enabled=true,required=true,startup_readiness="connection",default_tools_approval_mode="approve"`+githubEnv+env+`}`)
	required := approvalHooks(name)
	if turn != "" {
		required = append(required, commandHook("UserPromptSubmit", "", turn), commandHook("Stop", "", turn))
	}
	if project != "" {
		required = append(required, commandHook("UserPromptSubmit", "", project))
	}
	rulesRequired, err := rulesHooks(name, calls, missing)
	if err != nil {
		return none, err
	}
	required = append(required, rulesRequired...)
	flags, err = configure(dir, flags, state, required, inspect, func(final settings) error {
		if len(permissions) > 0 && final.Config.Permissions != name {
			return replaced(final.Layers, name)
		}
		server := final.Config.Servers[name]
		if !server.Enabled || !server.Required || server.Command != self || !slices.Equal(server.Args, []string{"approval", "serve", endpoint}) || server.ApprovalMode != "approve" {
			return errors.New("couldn't enable the private approval server, check managed MCP settings")
		}
		return verifyRepoHooks(final, rules, identify, missing)
	})
	if err != nil {
		return none, err
	}
	if len(folders) > 0 {
		if err := probe(dir, flags, profileFlags, profile, folders, userFile(layers), nil); err != nil {
			return none, err
		}
	}
	if workspace != nil {
		// The probe can load a temporary profile, but ChatGPT only has its name on resume.
		flags = slices.Delete(flags, permissionStart, permissionStart+len(permissions))
	}
	return flagSet{own: flags[:n:n], added: flags[n:], workspace: workspace, trust: trust, trusted: folder != ""}, nil
}

// verifyRepoHooks fails when final, the settings with the session's flags,
// keeps a repository bot-sessions approval hook on, or loads other rule
// hooks than missing left out.
func verifyRepoHooks(final settings, rules map[string]string, identify func(string) []string, missing map[string]string) error {
	off, repoState, err := disableRepoApproval(final)
	if err != nil {
		return err
	}
	if len(off) > 0 || len(repoState) > 0 {
		return errors.New("couldn't turn off the repository's bot-sessions approval hooks, check /hooks and managed settings")
	}
	remaining, duplicates, err := missingRules(final.Hooks, rules, identify)
	if err != nil {
		return err
	}
	if len(duplicates) > 0 || !maps.Equal(remaining, missing) {
		return errors.New("the enabled Codex rule hooks changed, check /hooks for conflicts")
	}
	return nil
}

// disableRepoApproval returns the flags and the hook state entries that turn
// off the approval server and hooks that opt-in writes into the project,
// because the session's own server asks for each command. The project's rule
// hooks stay, and missingRules counts them.
func disableRepoApproval(s settings) (flags, state []string, err error) {
	// Codex refuses a server table without a command in any config layer.
	if server := s.Config.Servers[ServerName]; server.Enabled {
		flags = []string{"-c", "mcp_servers." + ServerName + "={command=" + quote(server.Command) + ",enabled=false}"}
	}
	for _, h := range s.Hooks {
		if h.HandlerType != "mcpTool" || h.Server != ServerName || !h.active() {
			continue
		}
		if h.IsManaged {
			return nil, nil, fmt.Errorf("check Codex hook %s, policy keeps a bot-sessions approval hook that would ask for each command twice", h.Key)
		}
		state = append(state, quote(h.Key)+"={enabled=false}")
	}
	return flags, state, nil
}

// CheckHooks loads the hooks that a session in dir needs, as Settings does,
// without the sandbox probe, the private approval server's check and a
// thread. self is the bot-sessions program. problems explains each problem
// that keeps a session from starting. untrusted explains the repository's
// bot-sessions hooks that Codex skips until the maintainer trusts them.
func CheckHooks(dir, self string, rules map[string]string, calls []string, identify func(string) []string) (problems, untrusted []string) {
	return checkHooks(dir, self, rules, calls, identify, inspect)
}

func checkHooks(dir, self string, rules map[string]string, calls []string, identify func(string) []string, read func(string, []string) (settings, error)) (problems, untrusted []string) {
	current, err := read(dir, nil)
	if off := hooksOff(current); off != "" {
		return []string{off}, nil
	}
	if err != nil {
		return []string{err.Error()}, nil
	}
	untrusted = untrustedRepoHooks(current, identify)
	missing, state, err := missingRules(current.Hooks, rules, identify)
	if err != nil {
		return []string{err.Error()}, untrusted
	}
	flags, repoState, err := disableRepoApproval(current)
	if err != nil {
		return []string{err.Error()}, untrusted
	}
	state = append(state, repoState...)
	// The check reads the settings without starting the server.
	const name = "bot_sessions_check"
	flags = append(flags, "-c", "mcp_servers."+name+`={command=`+quote(self)+`,args=["approval","serve"],enabled=true,required=true}`)
	turn := HookProgram(self) + " session-hook --codex"
	required := append(approvalHooks(name), commandHook("UserPromptSubmit", "", turn), commandHook("Stop", "", turn))
	rulesRequired, err := rulesHooks(name, calls, missing)
	if err != nil {
		return []string{err.Error()}, untrusted
	}
	required = append(required, rulesRequired...)
	// The private approval server's check needs a running session.
	verify := func(final settings) error {
		return verifyRepoHooks(final, rules, identify, missing)
	}
	if _, err := configure(dir, flags, state, required, read, verify); err != nil {
		return []string{err.Error()}, untrusted
	}
	return nil, untrusted
}

// hooksOff explains the setting that turns hooks off in s, from the
// highest enabled layer that turns them off, or returns "" when hooks are
// on.
func hooksOff(s settings) string {
	for _, key := range []string{"hooks", "codex_hooks"} {
		if s.Config.Features[key] != false {
			continue
		}
		where := "a config layer"
		for _, l := range s.Layers {
			if l.Config.Features[key] == false && l.DisabledReason == "" {
				where = l.Name.File
				if where == "" {
					where = "the " + l.Name.Type + " settings"
				}
				break
			}
		}
		return "features." + key + " = false in " + where + " turns off the hooks that bot-sessions needs; remove the setting or set it to true"
	}
	return ""
}

// untrustedRepoHooks explains each repository bot-sessions hook that Codex
// skips: the hooks in a project folder that Codex skips, and each enabled
// hook that lacks trust.
func untrustedRepoHooks(s settings, identify func(string) []string) []string {
	var found []string
	for _, l := range s.Layers {
		if l.Name.DotCodexFolder != "" && l.DisabledReason != "" {
			found = append(found, "Codex skips "+l.Name.DotCodexFolder+": "+l.DisabledReason)
		}
	}
	var keys []string
	for _, h := range s.Hooks {
		owned := len(identify(h.Command)) > 0 || h.HandlerType == "mcpTool" && h.Server == ServerName
		if owned && h.Source != "sessionFlags" && h.Enabled && !h.active() {
			keys = append(keys, h.Key)
		}
	}
	if len(keys) > 0 {
		found = append(found, "Codex lacks trust for the bot-sessions hooks "+strings.Join(keys, ", "))
	}
	if len(found) == 0 {
		return nil
	}
	return append(found, Codex{}.TrustSteps())
}
