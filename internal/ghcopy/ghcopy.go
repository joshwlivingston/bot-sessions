// Package ghcopy keeps the local copy of GitHub: one SQLite database for
// the account, which holds the issues, pull requests and CI checks of every
// repository that a clone reads. bot-sessions reads the copy instead of
// GitHub, and a refresh keeps it current.
package ghcopy

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schema string

// schemaVersion is the PRAGMA user_version that schema.sql writes. Raise it
// with each change to schema.sql.
const schemaVersion = 5

// FileName is the database's file name.
const FileName = "bot-sessions.db"

// Dir is the bot-sessions folder in the user's cache folder, which holds the
// database, the refresh log and the refresh lock.
func Dir() (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "bot-sessions"), nil
}

// Repo is a repository: its host, such as github.com, and its OWNER/NAME.
type Repo struct {
	Host string
	Name string
}

func (r Repo) String() string { return r.Host + "/" + r.Name }

// ErrMissing reports a read from a repository that the copy has never
// filled.
var ErrMissing = errors.New("the local copy lacks the repository")

// DB is the open database.
type DB struct {
	db   *sql.DB
	path string
}

// Open opens the database at path, and creates it when it is missing. WAL
// lets reads run while a refresh writes. busy_timeout makes a second writer
// wait instead of failing. Each write transaction takes the write lock when
// it starts, so that two writers never deadlock on an upgrade.
func Open(path string) (*DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	// A memory map lets a new connection read pages without a read call
	// for each one, which halves the first read in a short-lived command.
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=mmap_size("+strconv.Itoa(mmapSize)+")&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	d := &DB{db: db, path: path}
	if err := d.migrate(); err != nil {
		db.Close()
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return d, nil
}

// mmapSize is how many bytes of the database SQLite maps into memory.
const mmapSize = 256 << 20

// Close closes the database.
func (d *DB) Close() error { return d.db.Close() }

// Path is the database's file.
func (d *DB) Path() string { return d.path }

// NewerError reports a copy that a newer bot-sessions wrote. An older
// process that rebuilt it would empty the copy and break the newer binary's
// commands, so the copy stays as it is.
type NewerError struct {
	Copy   int
	Binary int
}

func (e *NewerError) Error() string {
	return fmt.Sprintf("the local copy has schema version %d, and this bot-sessions has schema version %d; restart the process that runs the older bot-sessions", e.Copy, e.Binary)
}

// CheckVersion returns a *NewerError when a newer bot-sessions has rebuilt
// the copy since it was opened.
func (d *DB) CheckVersion() error {
	var v int
	if err := d.db.QueryRow("PRAGMA user_version").Scan(&v); err != nil {
		return err
	}
	return newer(v)
}

func newer(v int) error {
	if v > schemaVersion {
		return &NewerError{Copy: v, Binary: schemaVersion}
	}
	return nil
}

// migrate drops every table when the database's version is lower than
// schemaVersion, and creates the schema. The copy is a cache of GitHub, so
// the next refresh fills it again instead of a migration. A higher version
// returns a *NewerError and leaves the copy as it is.
func (d *DB) migrate() error {
	var v int
	if err := d.db.QueryRow("PRAGMA user_version").Scan(&v); err != nil {
		return err
	}
	if err := newer(v); err != nil {
		return err
	}
	if v == schemaVersion {
		return nil
	}
	return d.write(func(tx *sql.Tx) error {
		if err := tx.QueryRow("PRAGMA user_version").Scan(&v); err != nil || v == schemaVersion {
			return err
		}
		if err := newer(v); err != nil {
			return err
		}
		rows, err := tx.Query("SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'")
		if err != nil {
			return err
		}
		var tables []string
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				rows.Close()
				return err
			}
			tables = append(tables, name)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, t := range tables {
			if _, err := tx.Exec(`DROP TABLE "` + t + `"`); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(schema); err != nil {
			return err
		}
		_, err = tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", schemaVersion))
		return err
	})
}

// write runs f in one transaction, and commits it when f succeeds.
func (d *DB) write(f func(tx *sql.Tx) error) error {
	tx, err := d.db.BeginTx(context.Background(), nil)
	if err != nil {
		return err
	}
	if err := f(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// Meta is the meta table's row.
type Meta struct {
	// Generation rises with each saved write.
	Generation int64
	// PID and Started name the background refresh process, and PID is 0
	// when none was recorded.
	PID     int
	Started time.Time
	// Interval is the wait between the refresh's passes, or 0 when none was
	// saved.
	Interval time.Duration
}

// Meta reads the meta row.
func (d *DB) Meta() (Meta, error) {
	var m Meta
	var started, interval string
	err := d.db.QueryRow("SELECT generation, pid, started, interval FROM meta WHERE id = 1").Scan(&m.Generation, &m.PID, &started, &interval)
	if err != nil {
		return Meta{}, err
	}
	m.Started = parseTime(started)
	m.Interval, _ = time.ParseDuration(interval)
	return m, nil
}

// Generation reads the counter that each saved write raises.
func (d *DB) Generation() (int64, error) {
	var g int64
	err := d.db.QueryRow("SELECT generation FROM meta WHERE id = 1").Scan(&g)
	return g, err
}

// SetRefresher records the background refresh process.
func (d *DB) SetRefresher(pid int, started time.Time) error {
	_, err := d.db.Exec("UPDATE meta SET pid = ?, started = ? WHERE id = 1", pid, formatTime(&started))
	return err
}

// ClearRefresher removes the record of the refresh process pid, and keeps a
// record that names another process.
func (d *DB) ClearRefresher(pid int) error {
	_, err := d.db.Exec("UPDATE meta SET pid = 0, started = '' WHERE id = 1 AND pid = ?", pid)
	return err
}

// SetInterval saves the wait between the refresh's passes.
func (d *DB) SetInterval(interval time.Duration) error {
	_, err := d.db.Exec("UPDATE meta SET interval = ? WHERE id = 1", interval.String())
	return err
}

// RepoState is one row of the repos table.
type RepoState struct {
	Repo
	// Tracked is true for a repository that a clone reads, and false for one
	// that only another repository's items name.
	Tracked bool
	// Refreshed is when the last refresh succeeded, or zero before the first
	// fill.
	Refreshed time.Time
	// Error is the last failed refresh's message, or "" when it succeeded.
	Error string
}

// Track adds r as a tracked repository, and keeps its rows. A repository
// that was only referenced holds only its referenced items, so Track clears
// its refresh time and feeds, and the next refresh fills it.
func (d *DB) Track(r Repo) error {
	var tracked bool
	err := d.db.QueryRow("SELECT tracked FROM repos WHERE host = ? AND repo = ?", r.Host, r.Name).Scan(&tracked)
	if err == nil && tracked {
		return nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return d.write(func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO repos (host, repo, tracked) VALUES (?, ?, 1) ON CONFLICT (host, repo) DO UPDATE SET tracked = 1, refreshed = CASE WHEN tracked = 1 THEN refreshed ELSE '' END", r.Host, r.Name); err != nil {
			return err
		}
		_, err := tx.Exec("DELETE FROM feeds WHERE host = ? AND repo = ? AND NOT EXISTS (SELECT 1 FROM repos WHERE host = ? AND repo = ? AND refreshed <> '')", r.Host, r.Name, r.Host, r.Name)
		return err
	})
}

// Repos lists every repository, tracked ones first.
func (d *DB) Repos() ([]RepoState, error) {
	rows, err := d.db.Query("SELECT host, repo, tracked, refreshed, error FROM repos ORDER BY tracked DESC, host, repo")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var repos []RepoState
	for rows.Next() {
		var s RepoState
		var refreshed string
		if err := rows.Scan(&s.Host, &s.Name, &s.Tracked, &refreshed, &s.Error); err != nil {
			return nil, err
		}
		s.Refreshed = parseTime(refreshed)
		repos = append(repos, s)
	}
	return repos, rows.Err()
}

// State reads r's row, and reports false when the copy lacks r.
func (d *DB) State(r Repo) (RepoState, bool, error) {
	s := RepoState{Repo: r}
	var refreshed string
	err := d.db.QueryRow("SELECT tracked, refreshed, error FROM repos WHERE host = ? AND repo = ?", r.Host, r.Name).Scan(&s.Tracked, &refreshed, &s.Error)
	if errors.Is(err, sql.ErrNoRows) {
		return s, false, nil
	}
	if err != nil {
		return s, false, err
	}
	s.Refreshed = parseTime(refreshed)
	return s, true, nil
}

// Filled reports whether a refresh has filled r.
func (d *DB) Filled(r Repo) (bool, error) {
	s, ok, err := d.State(r)
	return ok && !s.Refreshed.IsZero(), err
}

// SetError saves the message of r's failed refresh, and keeps its rows.
func (d *DB) SetError(r Repo, msg string) error {
	return d.write(func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO repos (host, repo, tracked) VALUES (?, ?, 0) ON CONFLICT (host, repo) DO NOTHING", r.Host, r.Name); err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE repos SET error = ? WHERE host = ? AND repo = ?", msg, r.Host, r.Name); err != nil {
			return err
		}
		return bump(tx)
	})
}

// Feed is one REST list that the refresh asks GitHub for.
type Feed struct {
	Name string
	URL  string
	// ETag is the ETag of GitHub's last answer.
	ETag string
	// Mark is the newest entry that the refresh has read.
	Mark string
}

// Feeds reads r's feeds by name.
func (d *DB) Feeds(r Repo) (map[string]Feed, error) {
	rows, err := d.db.Query("SELECT feed, url, etag, mark FROM feeds WHERE host = ? AND repo = ?", r.Host, r.Name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	feeds := map[string]Feed{}
	for rows.Next() {
		var f Feed
		if err := rows.Scan(&f.Name, &f.URL, &f.ETag, &f.Mark); err != nil {
			return nil, err
		}
		feeds[f.Name] = f
	}
	return feeds, rows.Err()
}

// Refresh is what a successful refresh saves with its items.
type Refresh struct {
	Feeds []Feed
	At    time.Time
}

// Save replaces the rows of each item, and removes the rows of each number
// in gone, which names nothing on GitHub. It adds a referenced row in repos
// for each new repository that a reference names. With done, it also saves
// done's feeds, records the refresh's time and clears r's error. It raises
// the generation. Everything happens in one transaction, so a reader never
// sees half a refresh.
func (d *DB) Save(r Repo, items []Item, gone []int, done *Refresh) error {
	return d.write(func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO repos (host, repo, tracked) VALUES (?, ?, 0) ON CONFLICT (host, repo) DO NOTHING", r.Host, r.Name); err != nil {
			return err
		}
		for _, n := range gone {
			if err := deleteItem(tx, r, n); err != nil {
				return err
			}
			if _, err := tx.Exec("INSERT OR IGNORE INTO gone (host, repo, number) VALUES (?, ?, ?)", r.Host, r.Name, n); err != nil {
				return err
			}
		}
		for _, it := range items {
			if err := saveItem(tx, r, it); err != nil {
				return fmt.Errorf("saving #%d: %v", it.Number, err)
			}
		}
		if done != nil {
			for _, f := range done.Feeds {
				if _, err := tx.Exec("INSERT OR REPLACE INTO feeds (host, repo, feed, url, etag, mark) VALUES (?, ?, ?, ?, ?, ?)", r.Host, r.Name, f.Name, f.URL, f.ETag, f.Mark); err != nil {
					return err
				}
			}
			if _, err := tx.Exec("UPDATE repos SET refreshed = ?, error = '' WHERE host = ? AND repo = ?", formatTime(&done.At), r.Host, r.Name); err != nil {
				return err
			}
		}
		return bump(tx)
	})
}

func bump(tx *sql.Tx) error {
	_, err := tx.Exec("UPDATE meta SET generation = generation + 1 WHERE id = 1")
	return err
}

var itemTables = []string{"items", "refs", "comments", "changes", "checks"}

func deleteItem(tx *sql.Tx, r Repo, n int) error {
	for _, t := range itemTables {
		if _, err := tx.Exec("DELETE FROM "+t+" WHERE host = ? AND repo = ? AND number = ?", r.Host, r.Name, n); err != nil {
			return err
		}
	}
	return nil
}

func saveItem(tx *sql.Tx, r Repo, it Item) error {
	if err := deleteItem(tx, r, it.Number); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM gone WHERE host = ? AND repo = ? AND number = ?", r.Host, r.Name, it.Number); err != nil {
		return err
	}
	var labels, assignees, projects, autoMerge, requests, reviews string
	var err error
	for _, f := range []struct {
		to *string
		v  any
	}{{&labels, it.Labels}, {&assignees, it.Assignees}, {&projects, it.Projects}, {&requests, it.ReviewRequests}, {&reviews, it.Reviews}} {
		if *f.to, err = marshalList(f.v); err != nil {
			return err
		}
	}
	if it.AutoMerge != nil {
		b, err := json.Marshal(it.AutoMerge)
		if err != nil {
			return err
		}
		autoMerge = string(b)
	}
	h := it.Head
	if _, err := tx.Exec(`INSERT INTO items (host, repo, number, id, is_pr, state, title, body, labels, last_edited, timeline_updated, head_ref, head_repo, head_sha, base, mergeable,
		author, url, created, updated, milestone, comment_count, assignees, projects, is_draft, additions, deletions, auto_merge, review_requests, reviews)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.Host, r.Name, it.Number, it.ID, it.IsPR, it.State, it.Title, it.Body, labels, formatTime(it.LastEditedAt), formatTime(it.TimelineUpdatedAt),
		h.Branch, h.Repo, h.SHA, h.Base, h.Mergeable,
		it.Author, it.URL, formatTime(&it.CreatedAt), formatTime(&it.UpdatedAt), it.Milestone, it.CommentCount, assignees, projects,
		it.IsDraft, it.Additions, it.Deletions, autoMerge, requests, reviews); err != nil {
		return err
	}
	refs := map[string][]Ref{"blocked_by": it.BlockedBy, "sub_issue": it.SubIssues, "closes": it.Closes}
	if it.Parent != nil {
		refs["parent"] = []Ref{*it.Parent}
	}
	for kind, list := range refs {
		for i, ref := range list {
			repo := ref.Repository.NameWithOwner
			if repo == "" {
				repo = r.Name
			}
			if _, err := tx.Exec("INSERT INTO refs (host, repo, number, kind, position, ref_repo, ref_number, ref_state) VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
				r.Host, r.Name, it.Number, kind, i, repo, ref.Number, ref.State); err != nil {
				return err
			}
			if !strings.EqualFold(repo, r.Name) {
				if _, err := tx.Exec("INSERT INTO repos (host, repo, tracked) VALUES (?, ?, 0) ON CONFLICT (host, repo) DO NOTHING", r.Host, repo); err != nil {
					return err
				}
			}
		}
	}
	for i, c := range it.Comments {
		if _, err := tx.Exec("INSERT INTO comments (host, repo, number, position, author, body, url, created, last_edited) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
			r.Host, r.Name, it.Number, i, c.Author, c.Body, c.URL, formatTime(&c.CreatedAt), formatTime(c.LastEditedAt)); err != nil {
			return err
		}
	}
	for i, c := range it.Changes {
		if _, err := tx.Exec("INSERT INTO changes (host, repo, number, position, kind, at, subject) VALUES (?, ?, ?, ?, ?, ?, ?)",
			r.Host, r.Name, it.Number, i, c.Kind, formatTime(&c.At), c.Subject); err != nil {
			return err
		}
	}
	for i, c := range h.Checks {
		if _, err := tx.Exec("INSERT INTO checks (host, repo, number, position, name, workflow, event, started_at, completed_at, status, conclusion, state, url, description) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
			r.Host, r.Name, it.Number, i, c.Name, c.Workflow, c.Event, c.StartedAt, c.CompletedAt, c.Status, c.Conclusion, c.State, c.URL, c.Description); err != nil {
			return err
		}
	}
	return nil
}

func formatTime(t *time.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func parseTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

func timePtr(s string) *time.Time {
	if s == "" {
		return nil
	}
	t := parseTime(s)
	return &t
}

// Checked records a refresh of r that found nothing new, and clears r's
// error. It leaves the generation as it is, because no item changed.
func (d *DB) Checked(r Repo, at time.Time) error {
	_, err := d.db.Exec("UPDATE repos SET refreshed = ?, error = '' WHERE host = ? AND repo = ?", formatTime(&at), r.Host, r.Name)
	return err
}

// RunLog is the failed steps' log of one CI run.
type RunLog struct {
	// Attempt is the latest start of the run's failed checks when the log
	// was read.
	Attempt string
	Text    string
}

// SaveLog saves the failed steps' log of run in r, and raises the
// generation.
func (d *DB) SaveLog(r Repo, run string, log RunLog) error {
	return d.write(func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT OR REPLACE INTO logs (host, repo, run, attempt, log) VALUES (?, ?, ?, ?, ?)", r.Host, r.Name, run, log.Attempt, log.Text); err != nil {
			return err
		}
		return bump(tx)
	})
}

// Log reads the failed steps' log of run in r. ok is false when the copy
// lacks it.
func (d *DB) Log(r Repo, run string) (log RunLog, ok bool, err error) {
	err = d.db.QueryRow("SELECT attempt, log FROM logs WHERE host = ? AND repo = ? AND run = ?", r.Host, r.Name, run).Scan(&log.Attempt, &log.Text)
	if errors.Is(err, sql.ErrNoRows) {
		return RunLog{}, false, nil
	}
	return log, err == nil, err
}

// PruneLogs deletes each of r's logs whose run is missing from keep.
func (d *DB) PruneLogs(r Repo, keep []string) error {
	return d.write(func(tx *sql.Tx) error {
		rows, err := tx.Query("SELECT run FROM logs WHERE host = ? AND repo = ?", r.Host, r.Name)
		if err != nil {
			return err
		}
		var drop []string
		for rows.Next() {
			var run string
			if err := rows.Scan(&run); err != nil {
				rows.Close()
				return err
			}
			if !slices.Contains(keep, run) {
				drop = append(drop, run)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil || len(drop) == 0 {
			return err
		}
		for _, run := range drop {
			if _, err := tx.Exec("DELETE FROM logs WHERE host = ? AND repo = ? AND run = ?", r.Host, r.Name, run); err != nil {
				return err
			}
		}
		return bump(tx)
	})
}
