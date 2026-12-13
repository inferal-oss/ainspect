package opencode

import (
	"context"
	"database/sql"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/inferal-oss/ainspect/internal/harness"
)

func makeDB(t *testing.T, stmts ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "opencode.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	return path
}

func TestDescribeV2(t *testing.T) {
	now := time.Now().UnixMilli()
	path := makeDB(t,
		`CREATE TABLE session_v2 (id TEXT PRIMARY KEY, parent_id TEXT, directory TEXT NOT NULL, title TEXT,
			tokens_input INTEGER NOT NULL DEFAULT 0, tokens_output INTEGER NOT NULL DEFAULT 0, tokens_reasoning INTEGER NOT NULL DEFAULT 0,
			model TEXT, time_updated INTEGER, time_suspended INTEGER)`,
		`INSERT INTO session_v2 VALUES ('ses_a', NULL, '/src/app', 'Fix uploads', 100, 20, 3, '{"id":"claude-sonnet-4-5","providerID":"anthropic"}', `+itoa(now)+`, `+itoa(now)+`)`,
		`INSERT INTO session_v2 VALUES ('ses_b', 'ses_a', '/src/app', 'subtask', 0, 0, 0, NULL, `+itoa(now)+`, NULL)`,
	)
	got := NewAt(path).Describe(context.Background(), []string{"ses_a", "ses_b", "ses_missing"})
	a := got["ses_a"]
	if a.Title != "Fix uploads" || a.CWD != "/src/app" || a.Model != "claude-sonnet-4-5" || a.Tokens != 123 ||
		a.Status != "running" || a.UpdatedAt.UnixMilli() != now {
		t.Fatalf("ses_a %+v", a)
	}
	if b := got["ses_b"]; b.ParentID != "ses_a" || b.Status != "" {
		t.Fatalf("ses_b %+v", b)
	}
	if _, ok := got["ses_missing"]; ok {
		t.Fatal("described a missing session")
	}
}

func TestDescribeV1(t *testing.T) {
	path := makeDB(t,
		`CREATE TABLE session (id TEXT PRIMARY KEY, data TEXT)`,
		`INSERT INTO session VALUES ('ses_old', '{"title":"Old style","directory":"/src/old","time":{"updated":1797000000000}}')`,
	)
	s := NewAt(path).Describe(context.Background(), []string{"ses_old"})["ses_old"]
	if s.Title != "Old style" || s.CWD != "/src/old" || s.UpdatedAt.IsZero() {
		t.Fatalf("v1 %+v", s)
	}
}

func TestHosts(t *testing.T) {
	h := NewAt("")
	for exe, want := range map[string]string{"/usr/local/bin/opencode": "opencode", "/x/opencode-pty": "opencode shell daemon"} {
		if got := h.Host(harness.Process{Exe: exe, Args: []string{exe}}); got == nil || got.Label != want {
			t.Errorf("%s: %+v", exe, got)
		}
	}
	if got := h.Host(harness.Process{Exe: "/usr/local/bin/opencode", Args: []string{"opencode", "serve", "--service"}}); got.Label != "opencode server" {
		t.Errorf("server: %+v", got)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
