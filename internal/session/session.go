// Package session describes a session that bot-sessions opened: its record
// in sessions.json, and what differs from one workflow step to the next.
package session

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/runner"
)

// Session is a session that bot-sessions opened, as sessions.json records
// it. Its hand-over state and a draft session's filed issues change only
// through its methods.
type Session struct {
	Agent string
	// Model and Effort are the agent's model and effort, or "" when the
	// session left the agent's own setting in place.
	Model  string
	Effort string
	Issue  int
	Mode   string
	// WrapperPID is the bot-sessions session process that runs the agent
	// in the session's tab. It stays 0 until the wrapper starts.
	WrapperPID int
	AgentPID   int
	Worktree   string
	// Started follows the creation of the wrapper and the agent, because
	// the PID checks reject a process created after it.
	Started time.Time
	// ClosingPID is the process that is cleaning up the session, and
	// ClosingStarted is when it claimed the session. Another process leaves
	// the session alone while that process runs.
	ClosingPID     int
	ClosingStarted time.Time
	// Error is why the session failed to start. A record with an error
	// blocks no command, and the next wrapper's claim clears it.
	Error string
	// Auto is the auto list that a draft session writes to plans/N.auto
	// for each issue it files. nil leaves the issues without a file, and
	// an empty list writes an empty file.
	Auto []string

	// ready is true while the session has finished its step's work and
	// waits for the maintainer. prompted is when the maintainer last sent
	// the session a message.
	ready    bool
	prompted time.Time
	// next holds the arguments of a bot-sessions command that ran inside
	// the session and replaces it. The session's wrapper runs the command
	// after Claude Code exits. handOff is true once a turn that ends with
	// the session ready has ended after next was recorded, and stays true
	// after the wrapper takes next.
	next    []string
	handOff bool
	// reminded is true once the Stop hook has kept the current turn going
	// to run a hand-off command that the turn's last message shows. The
	// maintainer's next message clears it.
	reminded bool
	// restarted is true once restart, run inside the session, has opened
	// the tab that replaces it. The review gate then lets the session's turn
	// end without a branch review of HEAD. The new session's record starts
	// without it.
	restarted bool
	// filed is true after a draft session files an issue, and filedIssues
	// lists the issues that it filed.
	filed       bool
	filedIssues []int
}

// record is a Session's entry in sessions.json. Its field names and order
// match what earlier releases wrote.
type record struct {
	Agent          string    `json:"provider,omitempty"`
	Model          string    `json:"model,omitempty"`
	Effort         string    `json:"effort,omitempty"`
	Issue          int       `json:"issue"`
	Mode           string    `json:"mode"`
	WrapperPID     int       `json:"wrapperPid"`
	AgentPID       int       `json:"claudePid"`
	Worktree       string    `json:"worktree"`
	Started        time.Time `json:"started"`
	ClosingPID     int       `json:"closingPid,omitempty"`
	ClosingStarted time.Time `json:"closingStarted,omitzero"`
	Filed          bool      `json:"filed,omitempty"`
	FiledIssues    []int     `json:"filedIssues,omitempty"`
	Ready          bool      `json:"ready,omitempty"`
	Prompted       time.Time `json:"prompted,omitzero"`
	Next           []string  `json:"next,omitempty"`
	HandOff        bool      `json:"handOff,omitempty"`
	Reminded       bool      `json:"handOffReminded,omitempty"`
	Restarted      bool      `json:"restarted,omitempty"`
	Error          string    `json:"error,omitempty"`
	// Auto is a pointer, so an empty list survives as [].
	Auto *[]string `json:"auto,omitempty"`
}

func (s Session) MarshalJSON() ([]byte, error) {
	return json.Marshal(record{
		Agent:          s.Agent,
		Model:          s.Model,
		Effort:         s.Effort,
		Issue:          s.Issue,
		Mode:           s.Mode,
		WrapperPID:     s.WrapperPID,
		AgentPID:       s.AgentPID,
		Worktree:       s.Worktree,
		Started:        s.Started,
		ClosingPID:     s.ClosingPID,
		ClosingStarted: s.ClosingStarted,
		Filed:          s.filed,
		FiledIssues:    s.filedIssues,
		Ready:          s.ready,
		Prompted:       s.prompted,
		Next:           s.next,
		HandOff:        s.handOff,
		Reminded:       s.reminded,
		Restarted:      s.restarted,
		Error:          s.Error,
		Auto:           autoList(s.Auto),
	})
}

func (s *Session) UnmarshalJSON(data []byte) error {
	var r record
	if err := json.Unmarshal(data, &r); err != nil {
		return err
	}
	*s = Session{
		Agent:          r.Agent,
		Model:          r.Model,
		Effort:         r.Effort,
		Issue:          r.Issue,
		Mode:           r.Mode,
		WrapperPID:     r.WrapperPID,
		AgentPID:       r.AgentPID,
		Worktree:       r.Worktree,
		Started:        r.Started,
		ClosingPID:     r.ClosingPID,
		ClosingStarted: r.ClosingStarted,
		Error:          r.Error,
		ready:          r.Ready,
		prompted:       r.Prompted,
		next:           agentFlags(nextWithoutContinue(r.Next)),
		handOff:        r.HandOff,
		reminded:       r.Reminded,
		restarted:      r.Restarted,
		filed:          r.Filed,
		filedIssues:    r.FiledIssues,
	}
	if r.Auto != nil {
		s.Auto = append([]string{}, *r.Auto...)
	}
	return nil
}

func autoList(list []string) *[]string {
	if list == nil {
		return nil
	}
	return &list
}

// nextWithoutContinue drops a leading continue from a recorded hand-off
// command. An older bot-sessions recorded continue N for the step that
// bot-sessions N runs.
func nextWithoutContinue(next []string) []string {
	if len(next) > 0 && next[0] == "continue" {
		return next[1:]
	}
	return next
}

// agentFlags returns next with the --provider and --provider-args flags
// that earlier releases saved renamed to --agent and --agent-args, so the
// hand-off command still parses.
func agentFlags(next []string) []string {
	for i, w := range next {
		for old, renamed := range map[string]string{"--provider": "--agent", "--provider-args": "--agent-args"} {
			if w == old {
				next[i] = renamed
			} else if v, ok := strings.CutPrefix(w, old+"="); ok {
				next[i] = renamed + "=" + v
			}
		}
	}
	return next
}

// Ready reports whether the session has finished its step's work and waits
// for the maintainer.
func (s Session) Ready() bool { return s.ready }

// Prompted is when the maintainer last sent the session a message.
func (s Session) Prompted() time.Time { return s.prompted }

// Next is the bot-sessions command that the session's wrapper runs after
// Claude Code exits, or nil.
func (s Session) Next() []string { return slices.Clone(s.next) }

// HandedOff reports whether the session's tab passes to its next command.
func (s Session) HandedOff() bool { return s.handOff }

// Restarted reports whether restart, run inside the session, has opened the
// tab that replaces it.
func (s Session) Restarted() bool { return s.restarted }

// Prompt records a message from the maintainer at at. The session waits
// for its next turn to end.
func (s *Session) Prompt(at time.Time) {
	s.ready, s.prompted, s.reminded = false, at, false
}

// RemindHandOff records that the Stop hook keeps the current turn going
// once, to run a hand-off command that the turn's last message shows. It
// reports false, and records nothing, when the hook already kept the turn
// going or the session has a next command.
func (s *Session) RemindHandOff() bool {
	if s.reminded || len(s.next) > 0 {
		return false
	}
	s.reminded = true
	return true
}

// EndTurn records the end of a turn. ready is whether the step's work is
// done. A ready session with a next command hands off, because the turn's
// last message has reached the maintainer.
func (s *Session) EndTurn(ready bool) {
	s.ready = ready
	if ready && len(s.next) > 0 {
		s.handOff = true
	}
}

// RecordNext records args as the command that replaces the session after a
// turn that ends ready. It reports false, and records nothing, when the
// session already has a next command.
func (s *Session) RecordNext(args []string) bool {
	if len(s.next) > 0 {
		return false
	}
	s.next, s.handOff = slices.Clone(args), false
	return true
}

// TakeNext returns the next command and clears it. The session is marked
// as handed off, with neither process, so the next command closes nothing
// that still runs.
func (s *Session) TakeNext() []string {
	next := s.next
	s.next, s.handOff, s.WrapperPID, s.AgentPID = nil, true, 0, 0
	return next
}

// SetRestarted records whether restart has opened the session's
// replacement.
func (s *Session) SetRestarted(on bool) {
	s.restarted = on
}

// Known reports whether the session's mode is a step's. bot-sessions N
// leaves out a record with another mode, which an older bot-sessions wrote.
func (s Session) Known() bool {
	return s.Step() != nil
}

// InPlace reports whether the session runs in a folder that bot-sessions
// didn't create: a session without a mode, or a setup session. The wrapper
// drops its record when the agent exits, and the folder stays.
func (s Session) InPlace() bool {
	return s.Mode == "" || s.Mode == SetupMode
}

// HasIssue reports whether the session belongs to an issue. A session
// without a mode lacks one, and so does a step without an issue, such as
// draft. A record in a mode from an older release keeps its issue.
func (s Session) HasIssue() bool {
	if s.Mode == "" {
		return false
	}
	st := s.Step()
	return st == nil || st.HasIssue()
}

// Label names the session's issue as #N, or a session without an issue by
// its worktree's folder, such as draft-1 for a draft session or app for a
// session without a mode in C:\projects\app.
func (s Session) Label() string {
	if !s.HasIssue() {
		return filepath.Base(s.Worktree)
	}
	return fmt.Sprintf("#%d", s.Issue)
}

// Describe names the session, such as the plan session for #422. A mode
// from an older release keeps the name that it had in that release.
func (s Session) Describe() string {
	if st := s.Step(); st != nil {
		return st.Describe()
	}
	return issueStep{&s}.Describe()
}

// Closing reports whether a running process is cleaning up the session.
func (s Session) Closing() bool {
	return s.ClosingPID != 0 && runner.Alive(s.ClosingPID, s.ClosingStarted)
}
