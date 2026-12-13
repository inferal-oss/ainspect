// Package all assembles the harnesses ainspect uses: the built-in ones and
// any agent plugins found on this machine.
package all

import (
	"sync"

	"github.com/inferal-oss/ainspect/internal/agents"
	"github.com/inferal-oss/ainspect/internal/harness"
	"github.com/inferal-oss/ainspect/internal/harness/antigravity"
	"github.com/inferal-oss/ainspect/internal/harness/claude"
	"github.com/inferal-oss/ainspect/internal/harness/codex"
	"github.com/inferal-oss/ainspect/internal/harness/gemini"
	"github.com/inferal-oss/ainspect/internal/harness/goose"
	"github.com/inferal-oss/ainspect/internal/harness/omp"
	"github.com/inferal-oss/ainspect/internal/harness/opencode"
	"github.com/inferal-oss/ainspect/internal/harness/pi"
	"github.com/inferal-oss/ainspect/internal/harness/qwen"
	"github.com/inferal-oss/ainspect/internal/plugin"
	"github.com/inferal-oss/ainspect/internal/theme"
)

// Builtins returns the built-in harnesses, without looking for plugins.
func Builtins() []harness.Harness {
	return []harness.Harness{
		claude.New(agents.ClaudeDir()), codex.New(agents.CodexDir()),
		pi.New(), omp.New(), opencode.New(), qwen.New(), goose.New(), gemini.New(), antigravity.New(),
	}
}

// Default returns the built-in harnesses and discovered plugins, once per
// process, with their colours registered.
var Default = sync.OnceValue(func() []harness.Harness {
	hs := Builtins()
	// A plugin named like a built-in harness replaces it, so a format
	// change can be handled before ainspect catches up.
	for _, p := range plugin.Default().Harnesses() {
		replaced := false
		for i, h := range hs {
			if h.Name() == p.Name() {
				hs[i], replaced = p, true
			}
		}
		if !replaced {
			hs = append(hs, p)
		}
	}
	RegisterColors(hs)
	return hs
})

// RegisterColors gives each harness that declares a colour (built-in
// harnesses, and plugins through "color" in describe) that colour in the UI.
func RegisterColors(hs []harness.Harness) {
	for _, h := range hs {
		if c, ok := h.(harness.Colored); ok && c.Color() != "" {
			theme.SetAgentColor(h.Name(), c.Color())
		}
	}
}
