// Package theme holds ainspect's colours, shared by the TUI and plain output.
package theme

import (
	"hash/fnv"
	"image/color"
	"math"
	"sync"

	"charm.land/lipgloss/v2"
	colorful "github.com/lucasb-eyer/go-colorful"
)

// Palette, loosely after btop's default theme.
var (
	Border = lipgloss.Color("#4c566a")
	Accent = lipgloss.Color("#88c0d0")
	Title  = lipgloss.Color("#e5e9f0")
	Dim    = lipgloss.Color("#6b7280")
	Text   = lipgloss.Color("#d8dee9")
	SelBg  = lipgloss.Color("#2e3a4f")
	Claude = lipgloss.Color("#D97757")
	Codex  = lipgloss.Color("#7aa2f7")
	OK     = lipgloss.Color("#a3be8c")
	Warn   = lipgloss.Color("#ebcb8b")
	Err    = lipgloss.Color("#bf616a")
)

// Guardian accents: armed and calm, then rising severity.
var (
	GuardArmed    = lipgloss.Color("#7fd18b")
	GuardElevated = lipgloss.Color("#e5c06b")
	GuardHigh     = lipgloss.Color("#e8894a")
	GuardCritical = lipgloss.Color("#e0525a")
)

// Blend mixes a toward b by t in [0,1].
func Blend(a, b color.Color, t float64) color.Color {
	ca, _ := colorful.MakeColor(a)
	cb, _ := colorful.MakeColor(b)
	return lipgloss.Color(ca.BlendLab(cb, t).Clamped().Hex())
}

var gradStops = []string{"#50c878", "#a3be8c", "#ebcb8b", "#d08770", "#bf616a"}

const gradSteps = 32

var gradStyles = func() (out [gradSteps]lipgloss.Style) {
	stops := make([]colorful.Color, len(gradStops))
	for i, h := range gradStops {
		stops[i], _ = colorful.Hex(h)
	}
	for i := range gradSteps {
		f := float64(i) / (gradSteps - 1) * float64(len(stops)-1)
		j := int(math.Min(f, float64(len(stops)-2)))
		c := stops[j].BlendLab(stops[j+1], f-float64(j)).Clamped()
		out[i] = lipgloss.NewStyle().Foreground(lipgloss.Color(c.Hex()))
	}
	return out
}()

// Grad returns a foreground style on the green→red scale for f in [0,1].
func Grad(f float64) lipgloss.Style {
	return gradStyles[int(Clamp01(f)*(gradSteps-1)+0.5)]
}

// AgentColor is the brand-ish colour for an agent.
func AgentColor(agent string) color.Color {
	agentColors.RLock()
	c, ok := agentColors.m[agent]
	agentColors.RUnlock()
	if ok {
		return c
	}
	// A stable pick, so a plugin agent keeps its colour between runs.
	h := fnv.New32a()
	h.Write([]byte(agent))
	return pluginPalette[h.Sum32()%uint32(len(pluginPalette))]
}

var agentColors = struct {
	sync.RWMutex
	m map[string]color.Color
}{m: map[string]color.Color{}}

// SetAgentColor sets a plugin agent's colour, e.g. "#e5c07b".
func SetAgentColor(agent, hex string) {
	if _, err := colorful.Hex(hex); err != nil {
		return
	}
	agentColors.Lock()
	agentColors.m[agent] = lipgloss.Color(hex)
	agentColors.Unlock()
}

var pluginPalette = []color.Color{
	lipgloss.Color("#b48ead"), lipgloss.Color("#8fbcbb"), lipgloss.Color("#ebcb8b"),
	lipgloss.Color("#a3be8c"), lipgloss.Color("#d08770"), lipgloss.Color("#81a1c1"),
}

func Clamp01(f float64) float64 {
	switch {
	case f < 0 || math.IsNaN(f):
		return 0
	case f > 1:
		return 1
	}
	return f
}
