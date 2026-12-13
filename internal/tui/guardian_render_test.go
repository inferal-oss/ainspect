package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/inferal-oss/ainspect/internal/guardian"
	"github.com/inferal-oss/ainspect/internal/monitor"
	"github.com/inferal-oss/ainspect/internal/proc"
)

// TestGuardianViewRenders loads an intervention on this test process from a
// log, as a previous run would have left it, and checks the banner and the
// guardian view lay out at several sizes.
func TestGuardianViewRenders(t *testing.T) {
	infos, err := proc.List()
	if err != nil {
		t.Fatal(err)
	}
	var self proc.Info
	for _, in := range infos {
		if in.PID == os.Getpid() {
			self = in
		}
	}
	ref := guardian.ProcRef{PID: self.PID, Start: self.Start.UnixMicro()}
	log := guardian.OpenLog(filepath.Join(t.TempDir(), "g.jsonl"))
	iv := &guardian.Intervention{ID: "pause-test", Action: "pause", Target: ref, Name: "tui.test", Cmd: "tui.test -test.v",
		Agent: "claude", ChatTitle: "some chat", Since: time.Now(), Reason: "memory critical: test", Procs: []guardian.ProcRef{ref}}
	if err := log.Append(guardian.Event{Time: time.Now(), Kind: guardian.EventPause, Message: "paused tui.test", Intervention: iv}); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	m := &model{ctx: ctx, sampler: monitor.NewSampler(), opts: Options{Interval: time.Second, Sort: "cpu", ShowHosts: true},
		history: map[string][]float64{}, guard: guardian.New(guardian.DefaultPolicy(), guardian.System{}, log)}
	for range 2 {
		snap, err := m.sampler.Sample(ctx)
		if err != nil {
			t.Fatal(err)
		}
		m.ingest(snap)
		time.Sleep(200 * time.Millisecond)
	}
	if len(m.guard.Interventions()) != 1 {
		t.Skip("test process is not attributed to an agent chat here; nothing to render")
	}
	for _, gv := range []bool{false, true} {
		m.guardView = gv
		for _, sz := range [][2]int{{200, 50}, {120, 40}, {80, 24}} {
			m.width, m.height = sz[0], sz[1]
			out := m.render()
			if s := ansi.Strip(out); !strings.Contains(s, "⛨") || !strings.Contains(s, "· OFF") {
				t.Errorf("%dx%d: banner missing", sz[0], sz[1])
			}
			lines := strings.Split(out, "\n")
			if len(lines) > sz[1] {
				t.Errorf("%dx%d guard=%v: %d lines", sz[0], sz[1], gv, len(lines))
			}
			for i, l := range lines {
				if w := ansi.StringWidth(l); w != sz[0] {
					t.Errorf("%dx%d guard=%v: line %d is %d wide: %q", sz[0], sz[1], gv, i, w, ansi.Strip(l))
				}
			}
			if gv && sz[0] == 120 && os.Getenv("AINSPECT_DUMP") != "" {
				t.Logf("\n%s", ansi.Strip(out))
			}
		}
	}
}
