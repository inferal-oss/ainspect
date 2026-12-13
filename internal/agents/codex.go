package agents

import (
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// CodexThread is the subset of Codex's thread metadata ainspect displays.
type CodexThread struct {
	ID         string
	Rollout    string // transcript (rollout JSONL) path
	CreatedAt  time.Time
	Title      string
	CWD        string
	Model      string
	Source     string
	Originator string
	Tokens     int64
	UpdatedAt  time.Time
}

// CodexDir returns Codex's home directory.
func CodexDir() string {
	if d := os.Getenv("CODEX_HOME"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".codex")
}

// CodexStore looks up thread metadata in Codex's state database. The
// database is opened read-only and only for the duration of a query so we
// never hold locks Codex might be waiting on.
type CodexStore struct {
	dir string

	mu sync.Mutex
	// cache maps thread IDs to metadata; a nil entry records an ID the
	// database didn't know, so it isn't re-queried on every sample.
	cache   map[string]*CodexThread
	fetched time.Time
	ttl     time.Duration

	active   []*CodexThread // recently updated threads, for cwd inference
	activeAt time.Time
}

func NewCodexStore(dir string) *CodexStore {
	return &CodexStore{dir: dir, cache: map[string]*CodexThread{}, ttl: 5 * time.Second}
}

var stateDBRe = regexp.MustCompile(`state_(\d+)\.sqlite$`)

// stateDB picks the newest-schema state database (state_<N>.sqlite).
func (c *CodexStore) stateDB() string {
	paths, _ := filepath.Glob(filepath.Join(c.dir, "state_*.sqlite"))
	best, bestN := "", -1
	for _, p := range paths {
		m := stateDBRe.FindStringSubmatch(p)
		if m == nil {
			continue
		}
		if n, _ := strconv.Atoi(m[1]); n > bestN {
			best, bestN = p, n
		}
	}
	return best
}

// Threads returns metadata for the given thread IDs. Unknown IDs are
// omitted. Results are cached briefly since they back a live display.
func (c *CodexStore) Threads(ids []string) map[string]*CodexThread {
	c.mu.Lock()
	defer c.mu.Unlock()
	missing := false
	for _, id := range ids {
		if _, ok := c.cache[id]; !ok {
			missing = true
			break
		}
	}
	if missing || time.Since(c.fetched) > c.ttl {
		if fresh, err := c.query(ids); err == nil {
			// Rebuild from this query so threads no longer running are
			// dropped instead of accumulating forever.
			c.cache = make(map[string]*CodexThread, len(ids))
			for _, id := range ids {
				c.cache[id] = fresh[id]
			}
			c.fetched = time.Now()
		}
	}
	out := make(map[string]*CodexThread, len(ids))
	for _, id := range ids {
		if t := c.cache[id]; t != nil {
			out[id] = t
		}
	}
	return out
}

func (c *CodexStore) query(ids []string) (map[string]*CodexThread, error) {
	path := c.stateDB()
	if path == "" || len(ids) == 0 {
		return nil, fmt.Errorf("no codex state database")
	}
	dsn := (&url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_pragma=busy_timeout(500)&_pragma=query_only(1)"}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	cols, err := columns(db, "threads")
	if err != nil {
		return nil, err
	}
	// The schema evolves between Codex releases; select what exists.
	pick := func(name, fallback string) string {
		if cols[name] {
			return "COALESCE(" + name + ", " + fallback + ")"
		}
		return fallback
	}
	q := fmt.Sprintf(`SELECT id, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s FROM threads WHERE id IN (%s)`,
		pick("name", "''"), pick("title", "''"), pick("first_user_message", "''"),
		pick("cwd", "''"), pick("model", "''"), pick("source", "''"), pick("originator", "''"),
		pick("tokens_used", "0"), pick("updated_at_ms", "0"), pick("updated_at", "0"), pick("rollout_path", "''"),
		strings.TrimSuffix(strings.Repeat("?,", len(ids)), ","))
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]*CodexThread{}
	for rows.Next() {
		var t CodexThread
		var name, title, first string
		var updMS, upd int64
		if err := rows.Scan(&t.ID, &name, &title, &first, &t.CWD, &t.Model, &t.Source, &t.Originator, &t.Tokens, &updMS, &upd, &t.Rollout); err != nil {
			return nil, err
		}
		t.Title = firstNonEmpty(name, title, oneLine(first))
		switch {
		case updMS > 0:
			t.UpdatedAt = time.UnixMilli(updMS)
		case upd > 0:
			t.UpdatedAt = time.Unix(upd, 0)
		}
		out[t.ID] = &t
	}
	return out, rows.Err()
}

func columns(db *sql.DB, table string) (map[string]bool, error) {
	rows, err := db.Query("SELECT name FROM pragma_table_info(?)", table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		cols[n] = true
	}
	if len(cols) == 0 {
		return nil, fmt.Errorf("table %s not found", table)
	}
	return cols, rows.Err()
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s = strings.TrimSpace(s); s != "" {
			return s
		}
	}
	return ""
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 120 {
		return string(r[:120]) + "…"
	}
	return s
}

// ActiveThreads returns threads updated within the given window, with their
// working directories. Results are cached like Threads.
func (c *CodexStore) ActiveThreads(within time.Duration) []*CodexThread {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.activeAt) < c.ttl {
		return c.active
	}
	c.activeAt = time.Now()
	c.active = nil
	path := c.stateDB()
	if path == "" {
		return nil
	}
	dsn := (&url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_pragma=busy_timeout(500)&_pragma=query_only(1)"}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil
	}
	defer db.Close()
	cutoff := time.Now().Add(-within)
	rows, err := db.Query(`SELECT id, cwd, created_at FROM threads WHERE updated_at >= ? AND cwd != ''`, cutoff.Unix())
	if err != nil {
		return nil
	}
	defer rows.Close()
	for rows.Next() {
		var t CodexThread
		var created int64
		if rows.Scan(&t.ID, &t.CWD, &created) == nil {
			t.CreatedAt = time.Unix(created, 0)
			c.active = append(c.active, &t)
		}
	}
	return c.active
}
