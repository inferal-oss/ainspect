// Command screenshot renders ainspect's top view (or, with -burn, the
// burn browser) from synthetic data and writes it as an SVG, for the
// README:
//
//	go run ./tools/screenshot > docs/screenshot.svg
//	go run ./tools/screenshot -burn > docs/burn.svg
package main

import (
	"flag"
	"math"
	"os"
	"time"

	"github.com/inferal-oss/ainspect/internal/harness"
	"github.com/inferal-oss/ainspect/internal/harness/all"
	"github.com/inferal-oss/ainspect/internal/monitor"
	"github.com/inferal-oss/ainspect/internal/proc"
	"github.com/inferal-oss/ainspect/internal/sys"
	"github.com/inferal-oss/ainspect/internal/tui"
)

const (
	cols = 150
	rows = 38
)

func main() {
	// The harnesses' own colours, without discovering local plugins.
	all.RegisterColors(all.Builtins())
	burn := flag.Bool("burn", false, "render the burn browser")
	flag.Parse()
	if *burn {
		os.Stdout.WriteString(toSVG(burnFrame(), burnCols, burnRows))
		return
	}
	var snaps []*monitor.Snapshot
	start := time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)
	for i := range 90 {
		snaps = append(snaps, snapshot(start.Add(time.Duration(i)*time.Second), i))
	}
	frame := tui.RenderFrames(snaps, tui.Options{Interval: time.Second, Sort: "cpu", ShowHosts: true, Projects: true, Version: "v0.1.0"}, true, cols, rows)
	os.Stdout.WriteString(toSVG(frame, cols, rows))
}

type procSpec struct {
	pid, ppid int
	name, cmd string
	cpu       float64
	mem       uint64
}

func wave(i int, base, amp, period float64) float64 {
	return math.Max(0, base+amp*math.Sin(float64(i)/period))
}

func snapshot(t time.Time, i int) *monitor.Snapshot {
	gb := uint64(1 << 30)
	mb := uint64(1 << 20)
	mk := func(key, agent, id, title, cwd, model, status string, desktop bool, ps []procSpec) *monitor.Group {
		g := &monitor.Group{Key: key, Agent: agent, Kind: monitor.KindChat, ID: id, Title: title, CWD: cwd, Model: model,
			Status: status, Desktop: desktop, UpdatedAt: t.Add(-3 * time.Second), RootIsAgent: !desktop}
		if desktop {
			g.DesktopName = "Codex Desktop"
		}
		g.Project = monitor.Project{Key: cwd, Name: base(cwd)}
		for _, s := range ps {
			p := &monitor.Proc{PID: s.pid, PPID: s.ppid, Name: s.name, Cmd: s.name + " " + s.cmd, Start: t.Add(-time.Hour),
				Usage: proc.Usage{Mem: s.mem, Threads: 8}, CPUPct: s.cpu}
			g.Procs = append(g.Procs, p)
			g.CPUPct += s.cpu
			g.Mem += s.mem
		}
		monitor.OrderTreeForDemo(g)
		return g
	}
	growth := uint64(float64(i) * 40 * float64(mb))
	groups := []*monitor.Group{
		mk("codex:a", "codex", "0193a", "Speed up the release build", "/src/payments", "gpt-6.2", "", true, []procSpec{
			{100, 1, "zsh", "-lc cargo build --release", 0, 2 * mb},
			{101, 100, "cargo", "build --release", 1.5, 240 * mb},
			{102, 101, "rustc", "--crate-name payments_core --edition=2024", wave(i, 96, 4, 3), 2*gb + growth},
			{103, 101, "rustc", "--crate-name ledger --edition=2024", wave(i, 60, 40, 5), 900 * mb},
		}),
		mk("claude:b", "claude", "c4f2", "Add dark mode to the settings page", "/src/webapp", "", "busy", false, []procSpec{
			{200, 1, "claude", "", wave(i, 6, 4, 2), 380 * mb},
			{201, 200, "node", "vite build", wave(i, 45, 35, 6), 610 * mb},
		}),
		mk("pi:c", "pi", "0194c", "Fix the flaky upload test", "/src/payments", "claude-sonnet-4-5", "busy", false, []procSpec{
			{300, 1, "pi", "", 3, 160 * mb},
			{301, 300, "go", "test -count=20 ./upload", wave(i, 30, 25, 4), 420 * mb},
		}),
		mk("claude:d", "claude", "e81a", "Review the migration plan", "/src/infra", "", "idle", false, []procSpec{
			{400, 1, "claude", "", 0.4, 210 * mb},
		}),
	}
	groups[0].Subagents = []monitor.Subagent{{Subagent: harness.Subagent{ID: "s1", Name: "Hubble", Type: "benchmark", Running: true, UpdatedAt: t}}}
	app := &monitor.Group{Key: "app:codex", Agent: "codex", Kind: monitor.KindApp, ID: "codex", Title: "ChatGPT.app", Desktop: true}
	app.Procs = []*monitor.Proc{{PID: 900, Name: "ChatGPT", Start: t.Add(-time.Hour), Usage: proc.Usage{Mem: 900 * mb, Threads: 40}, CPUPct: 6}}
	app.CPUPct, app.Mem = 6, 900*mb
	groups = append(groups, app)
	var cpu float64
	for _, g := range groups {
		cpu += g.CPUPct
	}
	return &monitor.Snapshot{
		Time: t, Interval: time.Second, Groups: groups, NumCPU: 12,
		SysCPUPct: math.Min(cpu/12+8, 100), SysMem: sys.Memory{Total: 32 * gb, Used: 14*gb + growth},
		Pressure: sys.Pressure{FreePct: 61}, NetEnabled: true,
	}
}

func base(p string) string {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' {
			return p[i+1:]
		}
	}
	return p
}
