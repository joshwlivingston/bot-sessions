// Package history stores reported evidence for one issue across worktrees.
package history

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode/utf8"
)

type object = map[string]any

var fields = map[string]string{
	"finding":         "input expected basis entries",
	"decision":        "choice rationale reference",
	"assumption":      "claim disproof",
	"failed_approach": "attempt failure reference",
	"change":          "commit paths effect",
	"test":            "check revision outcome reference",
}

const filters = "id topic kind path after link_after"
const links = "conflicts_with replaces reason"
const entryFields = "method path first last observed unchecked"

func size(field string, n, limit int, unit string) error {
	if n > limit {
		return fmt.Errorf("%s has %d %s, exceeding the limit of %d", field, n, unit, limit)
	}
	return nil
}

func validateText(key, s string) error {
	limit := 160
	switch key {
	case "topic":
		limit = 48
	case "method", "check":
		limit = 96
	case "path", "paths", "reference", "basis":
		limit = 256
	case "kind":
		if fields[s] == "" {
			return errors.New("kind is invalid")
		}
	case "outcome":
		if !slices.Contains([]string{"passed", "failed", "skipped", "incomplete"}, s) {
			return errors.New("outcome is invalid")
		}
	}
	if err := size(key, utf8.RuneCountInString(s), limit, "characters"); err != nil {
		return err
	}
	if err := size(key, len(s), 256, "bytes"); err != nil {
		return err
	}
	if strings.TrimSpace(s) == "" || strings.ContainsAny(s, "\x00\r\n\v\f\u0085\u2028\u2029") {
		return fmt.Errorf("%s needs one nonblank line", key)
	}
	return nil
}

type parser struct {
	*json.Decoder
	chars int
}

// Tokens preserve duplicate keys, including escaped spellings.
func (p *parser) readObject(allowed string) (object, error) {
	if t, err := p.Token(); err != nil || t != json.Delim('{') {
		return nil, errors.New("expected an object")
	}
	m := object{}
	for p.More() {
		t, _ := p.Token()
		k, ok := t.(string)
		if !ok || !slices.Contains(strings.Fields(allowed), k) {
			return nil, errors.New("unknown field")
		}
		if m[k] != nil {
			return nil, fmt.Errorf("%s appears twice", k)
		}
		v, err := p.value(k)
		if err != nil {
			return nil, err
		}
		m[k] = v
	}
	if t, err := p.Token(); err != nil || t != json.Delim('}') {
		return nil, errors.New("invalid object")
	}
	return m, nil
}

func (p *parser) value(k string) (any, error) {
	t, _ := p.Token()
	switch k {
	case "entries", "paths", "findings":
		if t != json.Delim('[') {
			break
		}
		var list []any
		for p.More() {
			var v any
			var err error
			switch k {
			case "entries":
				var e object
				e, err = p.readObject(entryFields)
				if err == nil && (e["method"] == nil || e["path"] == nil || e["first"] == nil || e["last"] == nil || e["first"].(int) > e["last"].(int) || (e["unchecked"] == nil) == (e["observed"] == nil)) {
					err = errors.New("each entry needs a method, path, valid first and last lines and either observed or unchecked")
				}
				v = e
			case "paths":
				v, err = p.value("path")
			case "findings":
				v, err = p.value("id")
			}
			if err != nil {
				return nil, err
			}
			list = append(list, v)
		}
		if end, err := p.Token(); err == nil && end == json.Delim(']') && len(list) > 0 {
			return list, size(k, len(list), 8, "items")
		}
	case "id", "after", "link_after", "first", "last", "conflicts_with", "replaces":
		if n, ok := t.(json.Number); ok {
			if i, err := n.Int64(); err == nil && i > 0 && int64(int(i)) == i {
				return int(i), nil
			}
		}
	case "unchecked":
		if t == true {
			return true, nil
		}
	default:
		if s, ok := t.(string); ok {
			p.chars += utf8.RuneCountInString(s)
			return s, validateText(k, s)
		}
	}
	return nil, fmt.Errorf("%s has an invalid value", k)
}

func parse(raw []byte, query bool) (object, error) {
	if err := size("JSON", len(raw), 4096, "bytes"); err != nil {
		return nil, err
	}
	if !utf8.Valid(raw) {
		return nil, errors.New("invalid UTF-8")
	}
	allowed := filters
	if !query {
		allowed = "kind topic findings " + links
		for _, names := range fields {
			allowed += " " + names
		}
	}
	p := parser{Decoder: json.NewDecoder(bytes.NewReader(raw))}
	p.UseNumber()
	m, err := p.readObject(allowed)
	if err != nil {
		return nil, err
	}
	if _, err = p.Token(); err != io.EOF {
		return nil, errors.New("unexpected trailing data")
	}
	if err = size("record", p.chars, 768, "characters"); err != nil {
		return nil, err
	}
	if query {
		if m["id"] == nil && m["topic"] == nil && m["kind"] == nil && m["path"] == nil {
			return nil, errors.New("provide id, topic, kind or path")
		}
		if m["link_after"] != nil && (m["id"] == nil || m["after"] != nil) {
			return nil, errors.New("link_after requires an ID lookup without after")
		}
		return m, nil
	}
	kind, _ := m["kind"].(string)
	required := "kind topic " + fields[kind]
	for _, k := range strings.Fields(required) {
		if m[k] == nil {
			return nil, fmt.Errorf("%s is required", k)
		}
	}
	if kind == "change" {
		required += " findings"
	}
	for k := range m {
		if !slices.Contains(strings.Fields(required+" "+links), k) {
			return nil, fmt.Errorf("%s doesn't match kind", k)
		}
	}
	if (m["replaces"] == nil) != (m["reason"] == nil) || m["replaces"] != nil && m["conflicts_with"] != nil {
		return nil, errors.New("a replacement requires a reason and excludes conflicts_with")
	}
	if kind == "finding" {
		for _, v := range m["entries"].([]any) {
			if v.(object)["observed"] != nil {
				return m, nil
			}
		}
		return nil, errors.New("entries need at least one observation")
	}
	return m, nil
}
