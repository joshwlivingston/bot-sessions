package agent

import "strings"

// A focused choice and both answers distinguish a live permission menu
// from an ordinary numbered list in the conversation.
func PermissionMenu(text, cursor string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	focused, deny := false, false
	digits := ""
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			break
		}
		option, selected := strings.CutPrefix(line, cursor)
		option = strings.TrimSpace(option)
		if len(option) < 4 || option[0] < '1' || option[0] > '9' || option[1:3] != ". " {
			continue
		}
		label, _, _ := strings.Cut(strings.TrimSpace(option[3:]), " ")
		label = strings.TrimRight(label, ",.")
		yes := label == "Yes" || label == "Allow"
		no := label == "No" || label == "Deny"
		if !yes && !no {
			return ""
		}
		if digits != "" && option[0]+1 != digits[0] {
			return ""
		}
		digits = option[:1] + digits
		focused = focused || selected
		deny = deny || no
		if option[0] == '1' {
			if focused && deny && yes {
				return digits + "\x1b"
			}
			break
		}
	}
	return ""
}
