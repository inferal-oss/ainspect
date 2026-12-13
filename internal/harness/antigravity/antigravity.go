// Package antigravity is a limited harness for Google Antigravity (the
// desktop app, the IDE and the agy CLI).
//
// Antigravity's conversations are stored as undocumented protobuf and it
// sets no conversation ID in the commands it runs, so ainspect can only
// group its processes: the app, its agent language servers (labelled by
// product) and the CLI, with their tool runs beneath them. A CLI process
// resumed with --conversation <id> is shown as that conversation.
package antigravity

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/inferal-oss/ainspect/internal/harness"
	"github.com/inferal-oss/ainspect/internal/proc"
)

// Harness recognises Antigravity's processes.
type Harness struct {
	cwdOf func(pid int) (string, error)
	cwds  map[string]string
}

func New() *Harness { return &Harness{cwdOf: proc.CWD, cwds: map[string]string{}} }

func (h *Harness) Name() string         { return "antigravity" }
func (h *Harness) Color() string        { return "#34a853" }
func (h *Harness) SessionEnv() []string { return nil }

func (h *Harness) Host(p harness.Process) *harness.Host {
	base := filepath.Base(p.Exe)
	switch {
	case strings.HasPrefix(base, "language_server_") && isAntigravity(p):
		label := "antigravity agent"
		if product := flagValue(p.Args, "--app-data-dir"); product != "" {
			label += " (" + strings.TrimPrefix(strings.TrimPrefix(product, "antigravity"), "-") + ")"
			label = strings.Replace(label, " ()", " (app)", 1)
		}
		return &harness.Host{Kind: harness.KindHost, Label: label}
	case base == "agy":
		return &harness.Host{Kind: harness.KindHost, Label: "agy"}
	case strings.Contains(p.Exe, "/Antigravity.app/"):
		return &harness.Host{Kind: harness.KindApp, Label: "Antigravity.app"}
	}
	return nil
}

// isAntigravity tells Antigravity's language server from other products
// that ship one with the same name.
func isAntigravity(p harness.Process) bool {
	if strings.Contains(p.Exe, "ntigravity") {
		return true
	}
	return strings.HasPrefix(flagValue(p.Args, "--app-data-dir"), "antigravity")
}

func flagValue(args []string, flag string) string {
	for i, a := range args {
		if a == flag && i+1 < len(args) {
			return args[i+1]
		}
		if v, ok := strings.CutPrefix(a, flag+"="); ok {
			return v
		}
	}
	return ""
}

// Sync reports agy processes resumed with --conversation (or -c) as that
// conversation.
func (h *Harness) Sync(_ context.Context, procs map[int]harness.Process) []harness.Session {
	var out []harness.Session
	for _, p := range procs {
		if filepath.Base(p.Exe) != "agy" {
			continue
		}
		id := flagValue(p.Args, "--conversation")
		if id == "" {
			id = flagValue(p.Args, "-c")
		}
		if id == "" {
			continue
		}
		if cwd, err := h.cwdOf(p.PID); err == nil {
			h.cwds[id] = cwd
		}
		out = append(out, harness.Session{ID: id, RootPID: p.PID})
	}
	return out
}

// Describe knows only the working directory: titles and transcripts are
// in undocumented protobuf.
func (h *Harness) Describe(_ context.Context, ids []string) map[string]harness.Session {
	out := map[string]harness.Session{}
	home, _ := os.UserHomeDir()
	for _, id := range ids {
		s := harness.Session{ID: id, CWD: h.cwds[id]}
		if s.CWD != "" && s.CWD != home {
			s.Title = "agy · " + filepath.Base(s.CWD)
		}
		out[id] = s
	}
	return out
}
