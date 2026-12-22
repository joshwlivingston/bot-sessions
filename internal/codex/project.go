package codex

import (
	"errors"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
)

// OptIn fails, because bot-sessions can't yet write Codex's project hooks.
func (Codex) OptIn(string, []string, func(string) []string) ([]agent.File, error) {
	return nil, errors.New("opt-in for Codex CLI is unsupported for now")
}

// OptedIn reports false, because opt-in writes no Codex hooks.
func (Codex) OptedIn(string, func(string) []string) bool { return false }

// TrustSteps is empty, because opt-in writes no Codex hooks.
func (Codex) TrustSteps() string { return "" }
