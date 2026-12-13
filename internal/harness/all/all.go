// Package all assembles the harnesses ainspect uses: the built-in ones and
// any agent plugins found on this machine.
package all

import (
	"sync"

	"github.com/inferal-oss/ainspect/internal/agents"
	"github.com/inferal-oss/ainspect/internal/harness"
	"github.com/inferal-oss/ainspect/internal/harness/claude"
	"github.com/inferal-oss/ainspect/internal/harness/codex"
	"github.com/inferal-oss/ainspect/internal/plugin"
	"github.com/inferal-oss/ainspect/internal/theme"
)

// Default returns the built-in harnesses followed by discovered plugins,
// once per process. Plugin colours are registered with the theme.
var Default = sync.OnceValue(func() []harness.Harness {
	hs := []harness.Harness{claude.New(agents.ClaudeDir()), codex.New(agents.CodexDir())}
	hs = append(hs, plugin.Default().Harnesses()...)
	for _, h := range hs {
		if c, ok := h.(harness.Colored); ok && c.Color() != "" {
			theme.SetAgentColor(h.Name(), c.Color())
		}
	}
	return hs
})
