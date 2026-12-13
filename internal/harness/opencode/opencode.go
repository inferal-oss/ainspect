// Package opencode is the harness for opencode (github.com/sst/opencode).
//
// opencode runs sessions in a shared background service (`opencode serve`)
// and runs shell commands under a PTY daemon, so process ancestry says
// little; every command it runs carries OPENCODE_SESSION_ID. Session
// metadata comes from its SQLite database (~/.local/share/opencode/opencode.db).
package opencode

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/inferal-oss/ainspect/internal/harness"
	"github.com/inferal-oss/ainspect/internal/sqlitero"
)

// Harness reads opencode's database.
type Harness struct{ db string }

// New locates the database the way opencode does: OPENCODE_DB (a path or
// a file name), under $XDG_DATA_HOME/opencode (default ~/.local/share).
func New() *Harness {
	data := os.Getenv("XDG_DATA_HOME")
	if data == "" {
		home, _ := os.UserHomeDir()
		data = filepath.Join(home, ".local", "share")
	}
	name := os.Getenv("OPENCODE_DB")
	switch {
	case name == "":
		name = "opencode.db"
	case filepath.IsAbs(name):
		return &Harness{db: name}
	}
	return &Harness{db: filepath.Join(data, "opencode", name)}
}

// NewAt reads the database at path (for tests).
func NewAt(path string) *Harness { return &Harness{db: path} }

func (h *Harness) Name() string         { return "opencode" }
func (h *Harness) Color() string        { return "#f5a742" }
func (h *Harness) SessionEnv() []string { return []string{"OPENCODE_SESSION_ID"} }

func (h *Harness) Host(p harness.Process) *harness.Host {
	switch filepath.Base(p.Exe) {
	case "opencode":
		if slices.Contains(p.Args, "serve") {
			return &harness.Host{Kind: harness.KindHost, Label: "opencode server"}
		}
		return &harness.Host{Kind: harness.KindHost, Label: "opencode"}
	case "opencode-pty":
		return &harness.Host{Kind: harness.KindHost, Label: "opencode shell daemon"}
	}
	return nil
}

// Sync reports nothing: sessions run inside the shared server and are
// found through OPENCODE_SESSION_ID in the commands they run.
func (h *Harness) Sync(context.Context, map[int]harness.Process) []harness.Session { return nil }

// Describe reads sessions from the database: the current session_v2 table,
// or the 1.x session table whose rows hold a JSON blob.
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
	if cols, err := sqlitero.Columns(db, "session_v2"); err == nil {
		h.describeV2(db, cols, ids, out)
	} else if _, err := sqlitero.Columns(db, "session"); err == nil {
		h.describeV1(db, ids, out)
	}
	return out
}

func placeholders(n int) string { return strings.TrimSuffix(strings.Repeat("?,", n), ",") }

func args(ids []string) []any {
	out := make([]any, len(ids))
	for i, id := range ids {
		out[i] = id
	}
	return out
}

func (h *Harness) describeV2(db *sql.DB, cols map[string]bool, ids []string, out map[string]harness.Session) {
	p := func(c, fb string) string { return sqlitero.Pick(cols, c, fb) }
	q := `SELECT id, ` + p("title", "''") + `, ` + p("directory", "''") + `, ` + p("parent_id", "''") + `, ` +
		p("model", "''") + `, ` + p("tokens_input", "0") + `+` + p("tokens_output", "0") + `+` + p("tokens_reasoning", "0") + `, ` +
		p("time_updated", "0") + `, ` + p("time_suspended", "0") + ` FROM session_v2 WHERE id IN (` + placeholders(len(ids)) + `)`
	rows, err := db.Query(q, args(ids)...)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var s harness.Session
		var model string
		var updated, suspended int64
		if rows.Scan(&s.ID, &s.Title, &s.CWD, &s.ParentID, &model, &s.Tokens, &updated, &suspended) != nil {
			continue
		}
		var m struct {
			ID string `json:"id"`
		}
		if json.Unmarshal([]byte(model), &m) == nil {
			s.Model = m.ID
		}
		s.UpdatedAt = millis(updated)
		if suspended > 0 {
			s.Status = "running" // holds an execution claim
		}
		out[s.ID] = s
	}
}

func (h *Harness) describeV1(db *sql.DB, ids []string, out map[string]harness.Session) {
	rows, err := db.Query(`SELECT id, data FROM session WHERE id IN (`+placeholders(len(ids))+`)`, args(ids)...)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id, data string
		if rows.Scan(&id, &data) != nil {
			continue
		}
		var info struct {
			Title     string `json:"title"`
			Directory string `json:"directory"`
			ParentID  string `json:"parentID"`
			Time      struct {
				Updated int64 `json:"updated"`
			} `json:"time"`
		}
		if json.Unmarshal([]byte(data), &info) != nil {
			continue
		}
		out[id] = harness.Session{ID: id, Title: info.Title, CWD: info.Directory, ParentID: info.ParentID,
			UpdatedAt: millis(info.Time.Updated)}
	}
}

func millis(ms int64) time.Time {
	if ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}
