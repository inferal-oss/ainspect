package agents

import (
	"path/filepath"
	"strings"
)

// Host describes a process that serves agents but isn't itself one chat:
// a Codex app-server hosting many threads, or a desktop app's helpers.
type Host struct {
	Agent string // "claude" or "codex"
	Kind  string // "host" (one process tree) or "app" (whole desktop app)
	Label string
}

// ClassifyHost recognises agent infrastructure from an executable path and
// argument vector. It returns nil for everything else.
func ClassifyHost(exe string, args []string) *Host {
	base := filepath.Base(exe)
	switch {
	case base == "codex" || strings.HasPrefix(base, "codex-"):
		return &Host{Agent: "codex", Kind: "host", Label: "codex " + codexMode(args)}
	case base == "claude":
		return &Host{Agent: "claude", Kind: "host", Label: "claude (unregistered)"}
	case strings.Contains(exe, "/Claude.app/"):
		return &Host{Agent: "claude", Kind: "app", Label: bundleName(exe, "Claude.app")}
	case strings.Contains(exe, "/ChatGPT.app/"), strings.Contains(exe, "/Codex.app/"):
		return &Host{Agent: "codex", Kind: "app", Label: bundleName(exe, "ChatGPT.app")}
	}
	return nil
}

// bundleName returns the outermost ".app" bundle in exe, e.g. "ChatGPT.app"
// for ChatGPT.app/Contents/Frameworks/Codex Helper.app/....
func bundleName(exe, fallback string) string {
	if i := strings.Index(exe, ".app/"); i >= 0 {
		return filepath.Base(exe[:i+len(".app")])
	}
	return fallback
}

// codexMode extracts the subcommand ("app-server", "exec", ...) from argv,
// skipping "-c key=value" style options.
func codexMode(args []string) string {
	for i := 1; i < len(args); i++ {
		a := args[i]
		if a == "-c" || a == "--config" || a == "--enable" || a == "--disable" {
			i++
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		return a
	}
	return "tui"
}
