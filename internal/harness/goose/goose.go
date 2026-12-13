// Package goose is the harness for Goose (github.com/block/goose).
//
// Goose sets AGENT_SESSION_ID in the shell commands and MCP servers it
// runs, and keeps sessions in SQLite at <data>/sessions/sessions.db.
package goose

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/inferal-oss/ainspect/internal/harness"
	"github.com/inferal-oss/ainspect/internal/sqlitero"
)

// Harness reads Goose's session database.
type Harness struct{ db string }

// New finds the database: GOOSE_PATH_ROOT/data, else the XDG data
// directory, else the macOS application support directory.
func New() *Harness {
	home, _ := os.UserHomeDir()
	var candidates []string
	if root := os.Getenv("GOOSE_PATH_ROOT"); filepath.IsAbs(root) {
		candidates = append(candidates, filepath.Join(root, "data"))
	}
	data := os.Getenv("XDG_DATA_HOME")
	if data == "" {
		data = filepath.Join(home, ".local", "share")
	}
	candidates = append(candidates, filepath.Join(data, "goose"),
		filepath.Join(home, "Library", "Application Support", "Block.goose"),
		filepath.Join(home, "Library", "Application Support", "Block", "goose"))
	for _, c := range candidates {
		db := filepath.Join(c, "sessions", "sessions.db")
		if _, err := os.Stat(db); err == nil {
			return &Harness{db: db}
		}
	}
	return &Harness{db: filepath.Join(candidates[0], "sessions", "sessions.db")}
}

// NewAt reads the database at path (for tests).
func NewAt(path string) *Harness { return &Harness{db: path} }

func (h *Harness) Name() string         { return "goose" }
func (h *Harness) Color() string        { return "#e8a33d" }
func (h *Harness) SessionEnv() []string { return []string{"AGENT_SESSION_ID"} }

func (h *Harness) Host(p harness.Process) *harness.Host {
	switch base := filepath.Base(p.Exe); {
	case base == "goose", base == "goosed", strings.HasPrefix(base, "goose-"):
		return &harness.Host{Kind: harness.KindHost, Label: base}
	case strings.Contains(p.Exe, "/Goose.app/"):
		return &harness.Host{Kind: harness.KindApp, Label: "Goose.app"}
	}
	return nil
}

// Sync reports nothing; sessions are found through AGENT_SESSION_ID.
func (h *Harness) Sync(context.Context, map[int]harness.Process) []harness.Session { return nil }

// Describe reads sessions from the database.
func (h *Harness) Describe(_ context.Context, ids []string) map[string]harness.Session {
	out := map[string]harness.Session{}
	if len(ids) == 0 {
		return out
	}
	db, err := sqlitero.Open(h.db)
	if err != nil {
		return out
	}
	defer db.Close()
	cols, err := sqlitero.Columns(db, "sessions")
	if err != nil {
		return out
	}
	p := func(c, fb string) string { return sqlitero.Pick(cols, c, fb) }
	q := `SELECT id, ` + p("name", "''") + `, ` + p("description", "''") + `, ` + p("working_dir", "''") + `, ` +
		p("parent_session_id", "''") + `, ` + p("model_config_json", "''") + `, CAST(` + p("updated_at", "''") + ` AS TEXT), ` +
		p("accumulated_total_tokens", p("total_tokens", "0")) +
		` FROM sessions WHERE id IN (` + strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",") + `)`
	params := make([]any, len(ids))
	for i, id := range ids {
		params[i] = id
	}
	rows, err := db.Query(q, params...)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var s harness.Session
		var desc, model, updated string
		if rows.Scan(&s.ID, &s.Title, &desc, &s.CWD, &s.ParentID, &model, &updated, &s.Tokens) != nil {
			continue
		}
		if s.Title == "" {
			s.Title = desc
		}
		var mc struct {
			ModelName string `json:"model_name"`
		}
		if json.Unmarshal([]byte(model), &mc) == nil {
			s.Model = mc.ModelName
		}
		s.UpdatedAt = parseTime(updated)
		out[s.ID] = s
	}
	return out
}

func parseTime(s string) time.Time {
	// SQLite's CURRENT_TIMESTAMP is UTC without a zone.
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05", "2006-01-02T15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}
