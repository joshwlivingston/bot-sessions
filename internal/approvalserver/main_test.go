package approvalserver

import (
	"os"
	"testing"

	"github.com/joshwlivingston/bot-sessions/internal/gittest"
)

func TestMain(m *testing.M) {
	os.Exit(gittest.Run(m.Run))
}
