package codex

import (
	"regexp"
	"strings"

	"github.com/joshwlivingston/bot-sessions/internal/agent"
)

var permissionFooter = regexp.MustCompile(`(?i)(?:^|\n)\s*(?:press\s+)?enter\s+to\s+(confirm|submit)[^\n]*?\s+esc\s+to\s+cancel(?:\s+or\s+\S+\s+to\s+open\s+thread)?$`)

var confirmationField = regexp.MustCompile(`(?m)^[ \t]*Type\s+approve\s+[A-Za-z2-7]{6}\s*(?:[›❯>][^\n]*|Type your answer)?\s*\z`)

func PermissionKeys(screen string) string {
	screen = strings.TrimSpace(screen)
	footer := permissionFooter.FindStringSubmatchIndex(screen)
	if footer == nil {
		return ""
	}
	body := screen[:footer[0]]
	if strings.EqualFold(screen[footer[2]:footer[3]], "submit") {
		// The approval form needs a code typed by the maintainer.
		if confirmationField.MatchString(body) {
			return "\x1b"
		}
		return ""
	}
	return agent.PermissionMenu(body, "›")
}
