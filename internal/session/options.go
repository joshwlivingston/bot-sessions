package session

import (
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/runner"
)

// field is one Session field as a user option: its name without
// runner.OptionPrefix, how the field becomes the option's value, and how
// the value sets the field. An empty value is the field's zero value.
type field struct {
	name string
	get  func(s *Session) string
	set  func(s *Session, v string)
}

var fields = []field{
	textField("agent", func(s *Session) *string { return &s.Agent }),
	textField("model", func(s *Session) *string { return &s.Model }),
	textField("effort", func(s *Session) *string { return &s.Effort }),
	intField("issue", func(s *Session) *int { return &s.Issue }),
	textField("mode", func(s *Session) *string { return &s.Mode }),
	intField("wrapper-pid", func(s *Session) *int { return &s.WrapperPID }),
	intField("agent-pid", func(s *Session) *int { return &s.AgentPID }),
	textField("worktree", func(s *Session) *string { return &s.Worktree }),
	timeField("started", func(s *Session) *time.Time { return &s.Started }),
	intField("closing-pid", func(s *Session) *int { return &s.ClosingPID }),
	timeField("closing-started", func(s *Session) *time.Time { return &s.ClosingStarted }),
	textField("error", func(s *Session) *string { return &s.Error }),
	// nil leaves the issues without an auto file, unlike an empty list.
	{"auto", func(s *Session) string {
		if s.Auto == nil {
			return ""
		}
		return jsonValue(s.Auto)
	}, func(s *Session, v string) {
		if v != "" {
			s.Auto = []string{}
			_ = json.Unmarshal([]byte(v), &s.Auto)
		}
	}},
	boolField("ready", func(s *Session) *bool { return &s.ready }),
	timeField("prompted", func(s *Session) *time.Time { return &s.prompted }),
	listField("next", func(s *Session) *[]string { return &s.next }),
	boolField("hand-off", func(s *Session) *bool { return &s.handOff }),
	boolField("reminded", func(s *Session) *bool { return &s.reminded }),
	boolField("restarted", func(s *Session) *bool { return &s.restarted }),
	boolField("filed", func(s *Session) *bool { return &s.filed }),
	listField("filed-issues", func(s *Session) *[]int { return &s.filedIssues }),
}

func textField(name string, p func(*Session) *string) field {
	return field{name, func(s *Session) string { return *p(s) }, func(s *Session, v string) { *p(s) = v }}
}

func intField(name string, p func(*Session) *int) field {
	return field{name, func(s *Session) string {
		if *p(s) == 0 {
			return ""
		}
		return strconv.Itoa(*p(s))
	}, func(s *Session, v string) { *p(s), _ = strconv.Atoi(v) }}
}

func boolField(name string, p func(*Session) *bool) field {
	return field{name, func(s *Session) string {
		if *p(s) {
			return "1"
		}
		return ""
	}, func(s *Session, v string) { *p(s) = v == "1" }}
}

func timeField(name string, p func(*Session) *time.Time) field {
	return field{name, func(s *Session) string {
		if p(s).IsZero() {
			return ""
		}
		return p(s).Format(time.RFC3339Nano)
	}, func(s *Session, v string) { *p(s), _ = time.Parse(time.RFC3339Nano, v) }}
}

func listField[T any](name string, p func(*Session) *[]T) field {
	return field{name, func(s *Session) string {
		if len(*p(s)) == 0 {
			return ""
		}
		return jsonValue(*p(s))
	}, func(s *Session, v string) {
		*p(s) = nil
		if v != "" {
			_ = json.Unmarshal([]byte(v), p(s))
		}
	}}
}

func jsonValue(v any) string {
	data, _ := json.Marshal(v)
	return string(data)
}

// OptionNames lists the user options that hold a Session, without
// runner.OptionPrefix.
func OptionNames() []string {
	names := make([]string, len(fields))
	for i, f := range fields {
		names[i] = f.name
	}
	return names
}

// Options returns s as user options, with an empty value for each field
// that holds its zero value. Name stays out, because it names the
// multiplexer session that holds the options.
func (s Session) Options() map[string]string {
	options := make(map[string]string, len(fields))
	for _, f := range fields {
		options[f.name] = f.get(&s)
	}
	return options
}

// FromInfo reads a Session from a multiplexer session. A session whose
// process has exited lacks a wrapper.
func FromInfo(info runner.Info) Session {
	s := Session{Name: info.Name}
	for _, f := range fields {
		f.set(&s, info.Options[f.name])
	}
	if info.Dead {
		s.WrapperPID = 0
	}
	return s
}

// ChangedOptions lists the options in after whose values differ from
// before's, so one tmux call sets only what changed.
func ChangedOptions(before, after map[string]string) map[string]string {
	changed := map[string]string{}
	for _, k := range slices.Sorted(maps.Keys(after)) {
		if before[k] != after[k] {
			changed[k] = after[k]
		}
	}
	return changed
}
