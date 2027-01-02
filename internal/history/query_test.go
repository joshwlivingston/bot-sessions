package history

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestPages(t *testing.T) {
	for _, tc := range []struct {
		text  string
		count int
	}{{"", 8}, {strings.Repeat("x", 700), 5}, {strings.Repeat("\U0001f600", 700), 2}} {
		var records []*record
		for i := 1; i <= 17; i++ {
			records = append(records, &record{ID: i, Evidence: object{"topic": "orders", "input": tc.text}})
		}
		q := object{"topic": "orders"}
		seen := 0
		for {
			b, err := paginate(records, q, func(*record) {})
			var p page
			if err != nil || len(b) > 8192 || utf8.RuneCount(b) > 4096 || json.Unmarshal(b, &p) != nil || len(p.Records) == 0 {
				t.Fatalf("page %s: %v", b, err)
			}
			if seen == 0 && len(p.Records) != tc.count {
				t.Fatalf("got %d records, want %d", len(p.Records), tc.count)
			}
			for _, r := range p.Records {
				seen++
				if r.ID != seen {
					t.Fatal(r.ID, seen)
				}
			}
			if p.After == 0 {
				break
			}
			q["after"] = p.After
		}
		if seen != len(records) {
			t.Fatal(seen)
		}
	}
}

func TestLinkedPages(t *testing.T) {
	s := repository(t)
	if _, err := s.Record([]byte(finding)); err != nil {
		t.Fatal(err)
	}
	for _, ch := range "abcdefghi" {
		if _, err := s.Record([]byte(strings.Replace(finding, "B:1", string(ch), 1))); err != nil {
			t.Fatal(err)
		}
	}
	for q, want := range map[string]int{`{"id":1}`: 8, `{"id":1,"link_after":9}`: 1} {
		b, err := s.Query([]byte(q))
		var p page
		if err != nil || json.Unmarshal(b, &p) != nil || len(p.Records) != 1 {
			t.Fatal(err, string(b))
		}
		r := p.Records[0]
		if !r.Conflict || len(r.Related) != want || r.MoreLinks != (want == 8) || want == 1 && r.Related[0] != 10 {
			t.Fatal(string(b))
		}
	}
}

func TestReportedEvidence(t *testing.T) {
	s := repository(t)
	for _, raw := range []string{
		assumption,
		`{"kind":"decision","topic":"orders","choice":"filter by ID","rationale":"unique","reference":"#1"}`,
		`{"kind":"failed_approach","topic":"orders","attempt":"cache","failure":"wrong order","reference":"log"}`,
		`{"kind":"test","topic":"orders","revision":"missing","check":"smoke","outcome":"incomplete","reference":"log"}`,
	} {
		id, err := s.Record([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		var m object
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatal(err)
		}
		q, _ := json.Marshal(object{"kind": m["kind"]})
		b, err := s.Query(q)
		var p page
		if err != nil || json.Unmarshal(b, &p) != nil || len(p.Records) != 1 || p.Records[0].ID != id {
			t.Fatal(err, string(b))
		}
		r := p.Records[0]
		if (r.Status == "unverified") != (m["kind"] == "assumption") || (len(r.Unavailable) > 0) != (m["kind"] == "test") {
			t.Fatal(string(b))
		}
	}
}
