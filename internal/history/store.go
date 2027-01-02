package history

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"

	"github.com/joshwlivingston/bot-sessions/internal/git"
	_ "modernc.org/sqlite"
)

var unavailable = errors.New("issue history is unavailable. Inspect current sources independently")

type record struct {
	ID          int      `json:"id"`
	Stage       string   `json:"stage"`
	Head        string   `json:"head"`
	Evidence    object   `json:"evidence"`
	Digests     []string `json:"digests,omitempty"`
	Status      string   `json:"status"`
	Sources     []string `json:"sources,omitempty"`
	Unavailable []string `json:"unavailable,omitempty"`
	Conflict    bool     `json:"conflict,omitempty"`
	Superseded  bool     `json:"superseded,omitempty"`
	Related     []int    `json:"related,omitempty"`
	MoreLinks   bool     `json:"more_links,omitempty"`
}

func (s Session) open() (*sql.DB, error) {
	if s.Issue <= 0 || s.Worktree == "" || s.Stage == "" {
		return nil, unavailable
	}
	dir, err := (git.Git{}).CommonDir(s.Worktree)
	if err != nil {
		return nil, unavailable
	}
	dir = filepath.Join(dir, "bot-sessions")
	if os.MkdirAll(dir, 0700) != nil {
		return nil, unavailable
	}
	path := url.URL{Path: filepath.ToSlash(filepath.Join(dir, "history.db"))}
	db, err := sql.Open("sqlite", "file:"+path.EscapedPath()+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, unavailable
	}
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS evidence (
id INTEGER PRIMARY KEY, issue INTEGER NOT NULL, stage TEXT NOT NULL, head TEXT NOT NULL,
payload BLOB NOT NULL, digests BLOB NOT NULL, fingerprint BLOB NOT NULL,
UNIQUE(issue,fingerprint))`)
	if err != nil {
		db.Close()
		return nil, unavailable
	}
	return db, nil
}

func (s Session) load(db *sql.DB) ([]*record, error) {
	rows, err := db.Query("SELECT id,stage,head,payload,digests,fingerprint FROM evidence WHERE issue=? ORDER BY id", s.Issue)
	if err != nil {
		return nil, unavailable
	}
	defer rows.Close()
	var records []*record
	for rows.Next() {
		r := &record{Status: "reported"}
		var raw, digests, key []byte
		if rows.Scan(&r.ID, &r.Stage, &r.Head, &raw, &digests, &key) != nil {
			return nil, unavailable
		}
		r.Evidence, err = parse(raw, false)
		if err != nil || json.Unmarshal(digests, &r.Digests) != nil || len(r.Digests) != len(list(r.Evidence, "entries")) || !slices.Equal(key, r.key(s.Issue)) {
			return nil, unavailable
		}
		if r.Evidence["kind"] == "assumption" {
			r.Status = "unverified"
		}
		records = append(records, r)
	}
	if rows.Err() != nil {
		return nil, unavailable
	}
	return records, nil
}

func (r *record) key(issue int) []byte {
	data, _ := json.Marshal([]any{issue, r.Stage, r.Head, r.Evidence, r.Digests})
	hash := sha256.Sum256(data)
	return hash[:]
}

func (s Session) Record(raw []byte) (int, error) {
	m, err := parse(raw, false)
	if err != nil {
		return 0, err
	}
	r := &record{Stage: s.Stage, Evidence: m}
	r.Digests, err = s.capture(m)
	if err != nil {
		return 0, err
	}
	r.Head, err = (git.Git{}).Output(s.Worktree, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return 0, unavailable
	}
	if err = r.fits(); err != nil {
		return 0, err
	}
	db, err := s.open()
	if err != nil {
		return 0, err
	}
	defer db.Close()
	records, err := s.load(db)
	if err != nil {
		return 0, err
	}
	if err = validateLinks(records, m); err != nil {
		return 0, err
	}
	digests, _ := json.Marshal(r.Digests)
	key := r.key(s.Issue)
	// Targets are immutable. Only concurrent retries can collide.
	_, err = db.Exec("INSERT INTO evidence(issue,stage,head,payload,digests,fingerprint) VALUES(?,?,?,?,?,?) ON CONFLICT(issue,fingerprint) DO NOTHING", s.Issue, r.Stage, r.Head, raw, digests, key)
	if err != nil || db.QueryRow("SELECT id FROM evidence WHERE issue=? AND fingerprint=?", s.Issue, key).Scan(&r.ID) != nil {
		return 0, unavailable
	}
	return r.ID, nil
}

func validateLinks(records []*record, m object) error {
	byID := map[int]object{}
	for _, r := range records {
		byID[r.ID] = r.Evidence
	}
	for _, id := range list(m, "findings") {
		if byID[id.(int)]["kind"] != "finding" {
			return errors.New("findings must reference findings in this issue")
		}
	}
	if id, ok := m["conflicts_with"].(int); ok && byID[id] == nil {
		return errors.New("conflicts_with needs an ID in this issue")
	}
	if id, ok := m["replaces"].(int); ok {
		old := byID[id]
		if old["kind"] != m["kind"] || old["topic"] != m["topic"] || old["input"] != m["input"] {
			return errors.New("replaces needs matching kind, topic and input in this issue")
		}
		for _, v := range list(old, "entries") {
			if !slices.ContainsFunc(list(m, "entries"), func(w any) bool { return w.(object)["method"] == v.(object)["method"] && w.(object)["observed"] != nil }) {
				return errors.New("replaces needs an observation for every original method")
			}
		}
	}
	return nil
}

func (r *record) inspect(s Session) {
	for _, field := range []string{"head", "commit", "revision"} {
		hash, ok := r.Evidence[field].(string)
		if field == "head" {
			hash, ok = r.Head, true
		}
		if ok && !s.revision(hash) {
			r.Unavailable = append(r.Unavailable, field)
		}
	}
	for i, v := range list(r.Evidence, "entries") {
		e := v.(object)
		digest, state := s.source(e)
		if state == "" {
			switch {
			case digest != r.Digests[i]:
				state = "changed"
			case e["unchecked"] != nil:
				state = "unchecked"
			default:
				state = "current"
			}
		}
		r.Sources = append(r.Sources, state)
	}
}

func relate(records []*record) {
	byID := map[int]*record{}
	type observation struct{ topic, input, method, digest string }
	seen := map[observation][]*record{}
	connect := func(a, b *record, conflict bool) {
		if b == nil || a == b {
			return
		}
		a.Related = append(a.Related, b.ID)
		b.Related = append(b.Related, a.ID)
		if conflict {
			a.Conflict, b.Conflict = true, true
		}
	}
	for _, r := range records {
		m := r.Evidence
		byID[r.ID] = r
		for _, id := range list(m, "findings") {
			connect(r, byID[id.(int)], false)
		}
		if id, ok := m["replaces"].(int); ok && byID[id] != nil {
			byID[id].Superseded = true
			connect(r, byID[id], false)
		}
		if id, ok := m["conflicts_with"].(int); ok {
			connect(r, byID[id], true)
		}
		for i, v := range list(m, "entries") {
			e := v.(object)
			if e["observed"] == nil {
				continue
			}
			k := observation{m["topic"].(string), m["input"].(string), e["method"].(string), r.Digests[i]}
			for _, other := range seen[k] {
				for j, w := range list(other.Evidence, "entries") {
					prev := w.(object)
					if prev["method"] == e["method"] && other.Digests[j] == k.digest && prev["observed"] != nil && (prev["observed"] != e["observed"] || m["expected"] != other.Evidence["expected"]) {
						connect(r, other, true)
					}
				}
			}
			seen[k] = append(seen[k], r)
		}
	}
	for _, r := range records {
		slices.Sort(r.Related)
		r.Related = slices.Compact(r.Related)
	}
}
