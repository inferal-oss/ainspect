package monitor

import (
	"time"

	"github.com/inferal-oss/ainspect/internal/agents"
)

// Subagent is an agent a chat spawned.
type Subagent struct {
	agents.Subagent
	Running bool
	// Key is the subagent's own group when it runs processes (Codex child
	// threads); Claude subagents run inside the parent process.
	Key string
}

// SubagentWindow is how long finished subagents stay listed.
const SubagentWindow = 15 * time.Minute

const maxSubagents = 10

type subagentCache struct {
	at   time.Time
	list []agents.Subagent
}

// attachSubagents fills Subagents for chats and ParentKey for Codex child
// threads. Lookups are cached for a few seconds.
func (s *Sampler) attachSubagents(groups map[string]*Group, now time.Time) {
	var codexIDs []string
	for _, g := range groups {
		if g.Kind == KindChat && g.Agent == "codex" {
			codexIDs = append(codexIDs, g.ID)
		}
	}
	var children map[string][]agents.Subagent
	if len(codexIDs) > 0 {
		var parents map[string]string
		children, parents = s.codex.CodexFamily(codexIDs, SubagentWindow)
		for child, parent := range parents {
			if g := groups["codex:"+child]; g != nil {
				g.ParentKey = "codex:" + parent
			}
		}
	}
	for key, g := range groups {
		if g.Kind != KindChat {
			continue
		}
		var list []agents.Subagent
		switch g.Agent {
		case "claude":
			c, ok := s.subagents[key]
			if !ok || now.Sub(c.at) > 5*time.Second {
				c = subagentCache{at: now, list: agents.ClaudeSubagents(g.Transcript)}
				s.subagents[key] = c
			}
			list = c.list
		case "codex":
			list = children[g.ID]
		}
		g.Subagents = nil
		for _, sa := range list {
			sub := Subagent{Subagent: sa}
			if g.Agent == "codex" {
				sub.Key = "codex:" + sa.ID
				live := groups[sub.Key] != nil
				sub.Running = live || now.Sub(sa.UpdatedAt) < time.Minute
				if !live {
					sub.Key = ""
				}
			} else {
				sub.Running = !sa.Finished
			}
			if !sub.Running && now.Sub(sa.UpdatedAt) > SubagentWindow {
				continue
			}
			g.Subagents = append(g.Subagents, sub)
			if len(g.Subagents) == maxSubagents {
				break
			}
		}
	}
}
