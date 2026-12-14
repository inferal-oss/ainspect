package codex

import (
	"context"
	"database/sql"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"github.com/inferal-oss/ainspect/internal/harness"
)

var goalsDBRe = regexp.MustCompile(`goals_(\d+)\.sqlite$`)

// Goals reads the threads' goals (Codex's autonomous objectives, with an
// optional token budget) from its goals database, read-only.
func (h *Harness) Goals(ctx context.Context) map[string]harness.Goal {
	path := newest(filepath.Join(h.dir, "goals_*.sqlite"), goalsDBRe)
	if path == "" {
		return nil
	}
	dsn := (&url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_pragma=busy_timeout(500)&_pragma=query_only(1)"}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, `select thread_id, status, coalesce(token_budget, 0), tokens_used, time_used_seconds, updated_at_ms from thread_goals`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := map[string]harness.Goal{}
	for rows.Next() {
		var id string
		var g harness.Goal
		var secs, updated int64
		if rows.Scan(&id, &g.Status, &g.Budget, &g.Used, &secs, &updated) != nil {
			continue
		}
		g.Running, g.UpdatedAt = time.Duration(secs)*time.Second, time.UnixMilli(updated)
		out[id] = g
	}
	return out
}

// newest picks the file matching pattern with the highest schema number.
func newest(pattern string, re *regexp.Regexp) string {
	paths, _ := filepath.Glob(pattern)
	best, bestN := "", -1
	for _, p := range paths {
		if m := re.FindStringSubmatch(p); m != nil {
			if n, _ := strconv.Atoi(m[1]); n > bestN {
				best, bestN = p, n
			}
		}
	}
	return best
}
