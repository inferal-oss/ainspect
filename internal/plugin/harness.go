package plugin

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/inferal-oss/ainspect/internal/harness"
)

// pollEvery is how stale a plugin's session list may get before a refresh.
const pollEvery = 2 * time.Second

// Harness adapts a plugin to harness.Harness.
type Harness struct {
	p      *Plugin
	limits limitHistory
}

// Harnesses returns the usable plugins as harnesses.
func (r *Registry) Harnesses() []harness.Harness {
	out := make([]harness.Harness, 0, len(r.Plugins))
	for _, p := range r.Plugins {
		out = append(out, &Harness{p: p})
	}
	return out
}

func (h *Harness) Name() string { return h.p.Name() }

// Plugin returns the underlying plugin.
func (h *Harness) Plugin() *Plugin      { return h.p }
func (h *Harness) SessionEnv() []string { return h.p.Desc.SessionEnv }
func (h *Harness) Color() string        { return h.p.Desc.Color }

// ResumeCommand is the plugin's resume template with the session ID filled
// in, or nil when it has none.
func (h *Harness) ResumeCommand(id string) []string {
	var out []string
	for _, a := range h.p.Desc.Resume {
		out = append(out, strings.ReplaceAll(a, "{id}", id))
	}
	return out
}

func (h *Harness) Host(p harness.Process) *harness.Host {
	base := filepath.Base(p.Exe)
	for _, m := range h.p.Desc.Hosts {
		if (m.Exe != "" && m.Exe == base) || (m.PathContains != "" && strings.Contains(p.Exe, m.PathContains)) {
			kind := harness.KindHost
			if m.Kind == harness.KindApp {
				kind = harness.KindApp
			}
			label := m.Label
			if label == "" {
				label = h.Name() + " " + base
			}
			return &harness.Host{Kind: kind, Label: label}
		}
	}
	return nil
}

// Sync returns the plugin's sessions; the plugin decides what is listed,
// so they stay visible even without processes.
func (h *Harness) Sync(ctx context.Context, procs map[int]harness.Process) []harness.Session {
	sessions, _ := h.p.Sessions(ctx, pollEvery)
	out := make([]harness.Session, 0, len(sessions))
	for _, s := range sessions {
		if s.ID == "" {
			continue
		}
		hs := h.convert(s)
		if _, alive := procs[s.PID]; !alive {
			hs.RootPID = 0
		}
		out = append(out, hs)
	}
	return out
}

// Describe answers from the latest session list.
func (h *Harness) Describe(ctx context.Context, ids []string) map[string]harness.Session {
	sessions, _ := h.p.Sessions(ctx, pollEvery)
	byID := map[string]Session{}
	for _, s := range sessions {
		byID[s.ID] = s
	}
	out := map[string]harness.Session{}
	for _, id := range ids {
		if s, ok := byID[id]; ok {
			out[id] = h.convert(s)
		}
	}
	return out
}

func (h *Harness) convert(s Session) harness.Session {
	hs := harness.Session{
		ID: s.ID, RootPID: s.PID, Title: s.Title, CWD: s.CWD, Status: s.Status, Model: s.Model,
		Tokens: s.Tokens, UpdatedAt: s.UpdatedAt, ParentID: s.ParentID, Goto: s.Goto, ListIdle: !s.Ended,
		Ended: s.Ended,
	}
	if s.PID <= 1 {
		hs.RootPID = 0
	}
	if t := s.Transcript; t != nil && t.Path != "" {
		hs.Transcript = harness.Transcript{Path: t.Path, Format: t.Format}
		if hs.Transcript.Format == "" {
			hs.Transcript.Format = "ainspect"
		}
	}
	if s.Goto != nil {
		// The plugin knows how to reach the session; use it over a terminal.
		hs.Desktop = true
		hs.DesktopName = h.p.Desc.Display
		if hs.DesktopName == "" {
			hs.DesktopName = h.Name()
		}
	}
	for _, sa := range s.Subagents {
		sub := harness.Subagent{ID: sa.ID, Name: sa.Name, Type: sa.Type, Description: sa.Description,
			Running: sa.Running, UpdatedAt: sa.UpdatedAt}
		if sa.Transcript != nil {
			sub.Transcript = sa.Transcript.Path
		}
		hs.Subagents = append(hs.Subagents, sub)
	}
	return hs
}
