//go:build !windows

package codex

import (
	"testing"
	"time"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
)

func TestEndSkipsInterrupt(t *testing.T) {
	t.Parallel()
	var ended []int
	p := agent.Process{
		PID:       42,
		Interrupt: func(int) error { t.Error("End sent Ctrl+C"); return nil },
		End:       func(pid int, _ time.Time) error { ended = append(ended, pid); return nil },
	}
	if err := (Codex{}).End(p); err != nil || len(ended) != 1 || ended[0] != 42 {
		t.Errorf("End = %v, ended %v, want process 42 ended through the runner", err, ended)
	}
}
