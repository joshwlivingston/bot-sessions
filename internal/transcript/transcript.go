// Package transcript reads the JSON lines of a Claude Code transcript.
package transcript

import (
	"encoding/json"
	"strings"
)

// Line holds the fields of one transcript line that bot-sessions reads.
type Line struct {
	Type    string `json:"type"`
	IsMeta  bool   `json:"isMeta"`
	Cwd     string `json:"cwd"`
	Message struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

// ContentText reads message content written as a string or as a list of
// parts.
func ContentText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	json.Unmarshal(raw, &parts)
	var texts []string
	for _, p := range parts {
		if p.Type == "text" {
			texts = append(texts, p.Text)
		}
	}
	return strings.Join(texts, "\n")
}
