package agents

import (
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Subagent is an agent a chat spawned: a Claude Code subagent (running
// inside the parent process) or a Codex child thread.
type Subagent struct {
	ID          string
	Name        string // Claude: subagent name; Codex: nickname
	Type        string // Claude: agent type; Codex: role or agent path
	Description string
	Finished    bool
	UpdatedAt   time.Time
	Transcript  string
}

// ClaudeSubagents lists the subagents recorded beside a Claude Code
// session transcript (<session>/subagents/agent-*.meta.json).
func ClaudeSubagents(transcript string) []Subagent {
	if transcript == "" {
		return nil
	}
	dir := filepath.Join(strings.TrimSuffix(transcript, ".jsonl"), "subagents")
	metas, _ := filepath.Glob(filepath.Join(dir, "agent-*.meta.json"))
	var out []Subagent
	for _, mp := range metas {
		b, err := os.ReadFile(mp)
		if err != nil {
			continue
		}
		var m struct {
			AgentType   string `json:"agentType"`
			Description string `json:"description"`
			Name        string `json:"name"`
			Finished    bool   `json:"finished"`
		}
		if json.Unmarshal(b, &m) != nil {
			continue
		}
		id := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(mp), "agent-"), ".meta.json")
		sa := Subagent{ID: id, Name: m.Name, Type: m.AgentType, Description: m.Description, Finished: m.Finished,
			Transcript: filepath.Join(dir, "agent-"+id+".jsonl")}
		if fi, err := os.Stat(sa.Transcript); err == nil {
			sa.UpdatedAt = fi.ModTime()
		} else if fi, err := os.Stat(mp); err == nil {
			sa.UpdatedAt = fi.ModTime()
		}
		if sa.Name == "" {
			sa.Name = sa.Type
		}
		out = append(out, sa)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out
}

// CodexFamily returns, for the given thread IDs, their recently active
// child threads (keyed by parent) and their parents (keyed by child).
func (c *CodexStore) CodexFamily(ids []string, within time.Duration) (children map[string][]Subagent, parents map[string]string) {
	children, parents = map[string][]Subagent{}, map[string]string{}
	path := c.stateDB()
	if path == "" || len(ids) == 0 {
		return
	}
	dsn := (&url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_pragma=busy_timeout(500)&_pragma=query_only(1)"}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return
	}
	defer db.Close()
	if _, err := columns(db, "thread_spawn_edges"); err != nil {
		return // older Codex without subagents
	}
	cols, err := columns(db, "threads")
	if err != nil {
		return
	}
	pick := func(name, fallback string) string {
		if cols[name] {
			return "COALESCE(t." + name + ", " + fallback + ")"
		}
		return fallback
	}
	in := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, 0, len(ids)+1)
	for _, id := range ids {
		args = append(args, id)
	}
	q := `SELECT e.parent_thread_id, t.id, ` + pick("agent_nickname", "''") + `, ` + pick("agent_role", "''") + `, ` +
		pick("agent_path", "''") + `, ` + pick("title", "''") + `, t.updated_at, t.rollout_path
		FROM thread_spawn_edges e JOIN threads t ON t.id = e.child_thread_id
		WHERE e.parent_thread_id IN (` + in + `) AND t.updated_at >= ?`
	rows, err := db.Query(q, append(args, time.Now().Add(-within).Unix())...)
	if err == nil {
		for rows.Next() {
			var parent, role, path string
			var sa Subagent
			var upd int64
			if rows.Scan(&parent, &sa.ID, &sa.Name, &role, &path, &sa.Description, &upd, &sa.Transcript) != nil {
				continue
			}
			sa.UpdatedAt = time.Unix(upd, 0)
			sa.Type = role
			if sa.Type == "" && path != "" {
				sa.Type = filepath.Base(path)
			}
			children[parent] = append(children[parent], sa)
		}
		rows.Close()
	}
	rows, err = db.Query(`SELECT child_thread_id, parent_thread_id FROM thread_spawn_edges WHERE child_thread_id IN (`+in+`)`, args[:len(ids)]...)
	if err == nil {
		for rows.Next() {
			var child, parent string
			if rows.Scan(&child, &parent) == nil {
				parents[child] = parent
			}
		}
		rows.Close()
	}
	for p := range children {
		sort.Slice(children[p], func(i, j int) bool { return children[p][i].UpdatedAt.After(children[p][j].UpdatedAt) })
	}
	return
}
