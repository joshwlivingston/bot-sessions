package history

import (
	"encoding/json"
	"math"
	"slices"
	"unicode/utf8"
)

type page struct {
	Records []*record `json:"records"`
	After   int       `json:"after,omitempty"`
}

func (p page) encode() ([]byte, error) {
	b, err := json.Marshal(p)
	if err == nil {
		err = size("response", len(b), 8192, "bytes")
	}
	if err == nil {
		err = size("response", utf8.RuneCount(b), 4096, "characters")
	}
	return b, err
}

// Reserve room for flags and links that later evidence can add.
func (r record) fits() error {
	r.ID = math.MaxInt
	r.Status = "unverified"
	r.Unavailable = []string{"head", "revision"}
	r.Conflict, r.Superseded, r.MoreLinks = true, true, true
	for range r.Digests {
		r.Sources = append(r.Sources, "unreadable")
	}
	for range 8 {
		r.Related = append(r.Related, math.MaxInt)
	}
	_, err := (page{[]*record{&r}, math.MaxInt}).encode()
	return err
}

func (r *record) matches(q object) bool {
	after, _ := q["after"].(int)
	if r.ID <= after || q["id"] != nil && q["id"] != r.ID {
		return false
	}
	for _, k := range []string{"topic", "kind"} {
		if q[k] != nil && q[k] != r.Evidence[k] {
			return false
		}
	}
	path := q["path"]
	return path == nil || slices.Contains(list(r.Evidence, "paths"), path) || slices.ContainsFunc(list(r.Evidence, "entries"), func(v any) bool { return v.(object)["path"] == path })
}

func (s Session) Query(raw []byte) ([]byte, error) {
	q, err := parse(raw, true)
	if err != nil {
		return nil, err
	}
	db, err := s.open()
	if err != nil {
		return nil, err
	}
	defer db.Close()
	records, err := s.load(db)
	if err != nil {
		return nil, err
	}
	relate(records)
	return paginate(records, q, func(r *record) { r.inspect(s) })
}

func paginate(records []*record, q object, inspect func(*record)) ([]byte, error) {
	p := page{Records: []*record{}}
	cursor, _ := q["link_after"].(int)
	for _, original := range records {
		if !original.matches(q) {
			continue
		}
		if len(p.Records) == 8 {
			return p.encode()
		}
		r := *original
		inspect(&r)
		for len(r.Related) > 0 && r.Related[0] <= cursor {
			r.Related = r.Related[1:]
		}
		if len(r.Related) > 8 {
			r.MoreLinks = true
			r.Related = r.Related[:8]
		}
		next := page{append(p.Records, &r), r.ID}
		if _, err := next.encode(); err != nil {
			if len(p.Records) == 0 {
				return nil, err
			}
			return p.encode()
		}
		p = next
	}
	p.After = 0
	return p.encode()
}
