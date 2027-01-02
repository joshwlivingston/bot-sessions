package history

import (
	"sort"
	"strings"
)

// Schema describes the fields to clients. The parser also checks combinations
// and counts decoded text before any write.
func Schema(query bool) map[string]any {
	if query {
		return schema(filters)
	}
	names := "topic kind findings " + links
	for _, required := range fields {
		names += " " + required
	}
	s := schema(names)
	s["required"] = []string{"topic", "kind"}
	return s
}

func schema(names string) object {
	props := object{}
	for _, k := range strings.Fields(names) {
		field := object{"type": "string"}
		switch k {
		case "kind":
			var choices []string
			for kind, required := range fields {
				choices = append(choices, kind+" requires "+required+".")
			}
			sort.Strings(choices)
			if names != filters {
				field["description"] = strings.Join(choices, " ")
			}
		case "outcome":
			field["enum"] = []string{"passed", "failed", "skipped", "incomplete"}
		case "revision", "commit":
			field["description"] = "Use the full Git commit ID."
		case "reference":
			field["description"] = "Cite the decision's issue, comment or plan, or the result evidence."
		case "entries":
			field = object{"type": "array", "items": schema(entryFields), "description": "Include method, tracked path, first and last line numbers and either observed or unchecked=true."}
		case "paths":
			field = object{"type": "array", "items": object{"type": "string"}}
		case "findings":
			field = object{"type": "array", "items": object{"type": "integer"}}
		case "unchecked":
			field["type"] = "boolean"
		case "id", "first", "last", "after", "link_after", "conflicts_with", "replaces":
			field["type"] = "integer"
		}
		props[k] = field
	}
	return object{"type": "object", "properties": props, "additionalProperties": false}
}
