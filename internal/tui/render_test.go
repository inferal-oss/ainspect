package tui

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/inferal-oss/ainspect/internal/guardian"
	"github.com/inferal-oss/ainspect/internal/monitor"
)

// TestRenderFits renders a live snapshot at several terminal sizes and checks
// that every line fills the width exactly and the frame fits the height.
func TestRenderFits(t *testing.T) {
	ctx := context.Background()
	m := &model{ctx: ctx, sampler: monitor.NewSampler(), opts: Options{Interval: time.Second, Sort: "cpu", ShowHosts: true}, history: map[string][]float64{}, guard: guardian.New(guardian.DefaultPolicy(), guardian.System{}, nil)}
	for range 2 {
		snap, err := m.sampler.Sample(ctx)
		if err != nil {
			t.Fatal(err)
		}
		m.ingest(snap)
		time.Sleep(200 * time.Millisecond)
	}
	for _, view := range []int{0, 1, 2, 3, 4} {
		tree := view == 1
		m.tree = tree
		m.guardView = view == 2
		m.sched = view == 3
		m.byProject = view == 4
		m.refreshView()
		for _, sz := range [][2]int{{200, 50}, {160, 44}, {120, 40}, {80, 24}, {60, 15}} {
			m.width, m.height = sz[0], sz[1]
			out := m.render()
			lines := strings.Split(out, "\n")
			if len(lines) > sz[1] {
				t.Errorf("%dx%d tree=%v: %d lines", sz[0], sz[1], tree, len(lines))
			}
			for i, l := range lines {
				if w := ansi.StringWidth(l); w != sz[0] {
					t.Errorf("%dx%d tree=%v: line %d is %d wide: %q", sz[0], sz[1], tree, i, w, ansi.Strip(l))
				}
			}
			if os.Getenv("AINSPECT_DUMP") != "" && sz[0] == 160 && m.byProject {
				t.Logf("\n%s", ansi.Strip(out))
			}
		}
	}
}

func TestHelpFits(t *testing.T) {
	m := &model{opts: Options{Version: "v1.2.3"}}
	for _, sz := range [][2]int{{200, 50}, {120, 40}, {80, 40}} {
		out := m.helpPanel(sz[0], sz[1]-1)
		for i, l := range strings.Split(out, "\n") {
			if w := ansi.StringWidth(l); w != sz[0] {
				t.Errorf("%dx%d: line %d is %d wide", sz[0], sz[1], i, w)
			}
		}
		if sz[0] == 160 || os.Getenv("AINSPECT_DUMP") != "" && sz[0] == 120 {
			t.Logf("\n%s", ansi.Strip(out))
		}
	}
}
