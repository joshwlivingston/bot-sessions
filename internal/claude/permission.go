package claude

import (
	"regexp"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
)

var permissionFooter = regexp.MustCompile(`(?i)(?:^|\n)\s*Esc\s+to\s+cancel(?:\s*·\s*[^\n·]+)*$`)

func PermissionKeys(screen string) string {
	screen = strings.TrimSpace(screen)
	if footer := permissionFooter.FindStringIndex(screen); footer != nil {
		return agent.PermissionMenu(screen[:footer[0]], "❯")
	}
	return ""
}
