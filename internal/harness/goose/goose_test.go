package goose

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func TestGoose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		`CREATE TABLE sessions (id TEXT PRIMARY KEY, name TEXT NOT NULL DEFAULT '', description TEXT NOT NULL DEFAULT '',
			working_dir TEXT NOT NULL, updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP, accumulated_total_tokens INTEGER,
			model_config_json TEXT, parent_session_id TEXT)`,
		`INSERT INTO sessions VALUES ('20261212_1', 'Port the parser', '', '/src/app', '2026-12-12 10:00:00', 4200, '{"model_name":"gpt-6"}', NULL)`,
		`INSERT INTO sessions VALUES ('20261212_2', '', 'a description', '/src/app', '2026-12-12 10:05:00', NULL, NULL, '20261212_1')`,
	} {
		if _, err := db.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	got := NewAt(path).Describe(context.Background(), []string{"20261212_1", "20261212_2"})
	if s := got["20261212_1"]; s.Title != "Port the parser" || s.Model != "gpt-6" || s.Tokens != 4200 || s.CWD != "/src/app" || s.UpdatedAt.IsZero() {
		t.Fatalf("session 1 %+v", s)
	}
	if s := got["20261212_2"]; s.Title != "a description" || s.ParentID != "20261212_1" {
		t.Fatalf("session 2 %+v", s)
	}
}
