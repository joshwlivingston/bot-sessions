package agent

import (
	"strings"
	"testing"
)

func TestBlockStop(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	BlockStop(&b, "wait")
	if want := `{"decision":"block","reason":"wait"}` + "\n"; b.String() != want {
		t.Errorf("BlockStop wrote %q, want %q", b.String(), want)
	}
}
