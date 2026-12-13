package tui

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/inferal-oss/ainspect/internal/guardian"
	"github.com/inferal-oss/ainspect/internal/monitor"
)

// TestLogViewRenders opens the chat log of whichever chat runs this test
// (and the stdio view of this test process) and checks the layout.
func TestLogViewRenders(t *testing.T) {
	ctx := context.Background()
	m := &model{ctx: ctx, sampler: monitor.NewSampler(), opts: Options{Interval: time.Second, Sort: "cpu", ShowHosts: true},
		history: map[string][]float64{}, guard: guardian.New(guardian.DefaultPolicy(), guardian.System{}, nil)}
	for range 2 {
		snap, err := m.sampler.Sample(ctx)
		if err != nil {
			t.Fatal(err)
		}
		m.ingest(snap)
		time.Sleep(200 * time.Millisecond)
	}
	var g *monitor.Group
	var self *monitor.Proc
	for _, grp := range m.snap.Groups {
		for _, p := range grp.Procs {
			if p.PID == os.Getpid() {
				g, self = grp, p
			}
		}
	}
	if g == nil {
		t.Skip("test process is not attributed to an agent chat here")
	}
	for _, open := range []func(){func() { m.openChatLog(g) }, func() { m.openStdio(g, self) }} {
		open()
		for _, sz := range [][2]int{{200, 50}, {120, 40}, {80, 24}} {
			m.width, m.height = sz[0], sz[1]
			out := m.render()
			lines := strings.Split(out, "\n")
			if len(lines) > sz[1] {
				t.Errorf("%dx%d: %d lines", sz[0], sz[1], len(lines))
			}
			for i, l := range lines {
				if w := ansi.StringWidth(l); w != sz[0] {
					t.Errorf("%dx%d: line %d is %d wide: %q", sz[0], sz[1], i, w, ansi.Strip(l))
				}
			}
			if sz[0] == 120 && os.Getenv("AINSPECT_DUMP") != "" {
				t.Logf("\n%s", ansi.Strip(out))
			}
		}
		// Scrolling up pauses following and eventually loads earlier lines.
		m.width, m.height = 120, 40
		m.render()
		m.scrollLog(-5, 20)
		if m.logv.follow && m.logv.empty == "" {
			t.Error("scrolling up did not pause following")
		}
		m.logKey("end")
		if !m.logv.follow {
			t.Error("End did not resume following")
		}
	}
}

// TestStdioFollowsRedirectedOutput checks that a process writing stdout to
// a file (even an Apple shell, whose environment is hidden) is followed.
func TestStdioFollowsRedirectedOutput(t *testing.T) {
	out := t.TempDir() + "/build.log"
	cmd := exec.Command("/bin/sh", "-c", `i=0; while :; do i=$((i+1)); echo "tick $i"; sleep 0.05; done > "$0"`, out)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	time.Sleep(300 * time.Millisecond)

	m := &model{guard: guardian.New(guardian.DefaultPolicy(), guardian.System{}, nil), width: 100, height: 30}
	g := &monitor.Group{Key: "k", Agent: "claude", Kind: monitor.KindChat}
	m.openStdio(g, &monitor.Proc{PID: cmd.Process.Pid, Name: "sh"})
	if m.logv.file == nil {
		t.Fatalf("not following: %s", m.logv.empty)
	}
	before := len(m.logv.file.Lines())
	time.Sleep(300 * time.Millisecond)
	m.pollLog()
	lines := m.logv.file.Lines()
	if len(lines) <= before || !strings.HasPrefix(lines[len(lines)-1], "tick ") {
		t.Fatalf("did not follow new output: %d → %d lines", before, len(lines))
	}
}
