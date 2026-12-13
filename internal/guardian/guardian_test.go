package guardian

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inferal-oss/ainspect/internal/control"
	"github.com/inferal-oss/ainspect/internal/monitor"
	"github.com/inferal-oss/ainspect/internal/proc"
	"github.com/inferal-oss/ainspect/internal/sys"
)

type fakeActuator struct {
	paused, resumed, deprioritized []int
	restored                       []control.Prior
	protected                      map[int]bool
	notes                          int
	failPause                      bool
}

func pidsOf(refs []ProcRef) []int {
	out := make([]int, len(refs))
	for i, r := range refs {
		out[i] = r.PID
	}
	return out
}

func (f *fakeActuator) Pause(refs []ProcRef) (int, error) {
	if f.failPause {
		return 0, errors.New("operation not permitted")
	}
	f.paused = append(f.paused, pidsOf(refs)...)
	return len(refs), nil
}
func (f *fakeActuator) Resume(refs []ProcRef) (int, error) {
	f.resumed = append(f.resumed, pidsOf(refs)...)
	return len(refs), nil
}
func (f *fakeActuator) Deprioritize(refs []ProcRef) ([]control.Prior, error) {
	f.deprioritized = append(f.deprioritized, pidsOf(refs)...)
	out := make([]control.Prior, len(refs))
	for i, r := range refs {
		out[i] = control.Prior{PID: r.PID}
	}
	return out, nil
}
func (f *fakeActuator) Restore(p []control.Prior) error {
	f.restored = append(f.restored, p...)
	return nil
}
func (f *fakeActuator) Protected() map[int]bool { return f.protected }
func (f *fakeActuator) Alive(ProcRef) bool      { return true }
func (f *fakeActuator) Notify(string, string)   { f.notes++ }

var t0 = time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)

// snapshot builds a Claude chat: claude (100) → bash (101) → rustc (102),
// plus an idle tool run, sleep (200).
func snapshot(sec int, freePct float64, rustcMem uint64, cpu float64) *monitor.Snapshot {
	start := t0.Add(-time.Hour)
	p := func(pid, ppid, depth int, name string, mem uint64, cpu float64) *monitor.Proc {
		return &monitor.Proc{PID: pid, PPID: ppid, Depth: depth, Name: name, Start: start, CPUPct: cpu,
			Usage: proc.Usage{Mem: mem}}
	}
	return &monitor.Snapshot{
		Time:      t0.Add(time.Duration(sec) * time.Second),
		NumCPU:    8,
		SysCPUPct: cpu / 8,
		Pressure:  sys.Pressure{FreePct: freePct, Known: true},
		Groups: []*monitor.Group{{
			Key: "claude:s1", Agent: "claude", Kind: monitor.KindChat, ID: "s1", Title: "chat", RootPID: 100, RootIsAgent: true,
			CPUPct: cpu,
			Procs: []*monitor.Proc{
				p(100, 1, 0, "claude", 200<<20, 1),
				p(101, 100, 1, "bash", 2<<20, 0),
				p(102, 101, 2, "rustc", rustcMem, cpu),
				p(200, 100, 1, "sleep", 1<<20, 0),
			},
		}},
	}
}

func TestEscalatesThenRestores(t *testing.T) {
	act := &fakeActuator{protected: map[int]bool{}}
	log := OpenLog(filepath.Join(t.TempDir(), "g.jsonl"))
	g := New(DefaultPolicy(), act, log)
	g.Act = true

	// Healthy and flat: nothing happens.
	for s := 0; s < 5; s++ {
		g.Observe(snapshot(s, 40, 1<<30, 100))
	}
	if g.Status().Level != LevelOK || len(act.deprioritized)+len(act.paused) > 0 {
		t.Fatalf("acted while healthy: %+v", g.Status())
	}

	// rustc grows 50MB/s while free memory drops 0.25%/s from 40%: the ETA
	// to the floor falls through the High and then Critical thresholds.
	free, mem := 40.0, uint64(1<<30)
	var paused bool
	for s := 5; s < 300 && !paused; s++ {
		g.Observe(snapshot(s, free, mem, 100))
		free -= 0.25
		mem += 50 << 20
		paused = len(act.paused) > 0
	}
	if len(act.deprioritized) == 0 {
		t.Fatal("never deprioritized before pausing")
	}
	if !paused {
		t.Fatalf("never paused; status %+v", g.Status())
	}
	// The tool run (bash 101 and rustc 102) is acted on; the agent itself
	// and the idle sleep are not.
	for _, pid := range append(act.paused, act.deprioritized...) {
		if pid == 100 || pid == 200 {
			t.Fatalf("acted on pid %d", pid)
		}
	}
	ivs := g.Interventions()
	if len(ivs) != 1 || ivs[0].Action != "pause" || ivs[0].Target.PID != 101 {
		t.Fatalf("interventions %+v", ivs)
	}

	// A fresh guardian reading the same log sees the active pause.
	if g2 := New(DefaultPolicy(), act, log); len(g2.Interventions()) != 1 {
		t.Fatalf("log replay found %d interventions", len(g2.Interventions()))
	}

	if _, err := g.Restore(ivs[0].ID); err != nil {
		t.Fatal(err)
	}
	if len(act.resumed) != 2 || len(g.Interventions()) != 0 {
		t.Fatalf("resumed %v, active %d", act.resumed, len(g.Interventions()))
	}
	// Restored processes are exempt: still critical, but no new pause.
	before := len(act.paused)
	for s := 300; s < 310; s++ {
		g.Observe(snapshot(s, 4, mem, 100))
		mem += 200 << 20
	}
	if len(act.paused) != before {
		t.Fatal("re-paused an exempt process")
	}
	if g2 := New(DefaultPolicy(), act, log); len(g2.Interventions()) != 0 {
		t.Fatal("log replay still shows the restored intervention")
	}
}

func TestWatchOnlyNeverActs(t *testing.T) {
	act := &fakeActuator{protected: map[int]bool{}}
	g := New(DefaultPolicy(), act, nil)
	mem := uint64(1 << 30)
	for s := 0; s < 30; s++ {
		g.Observe(snapshot(s, 30-float64(s), mem, 100))
		mem += 200 << 20
	}
	if g.Status().Level != LevelCritical {
		t.Fatalf("level %v", g.Status().Level)
	}
	if len(act.paused)+len(act.deprioritized) > 0 || act.notes > 0 {
		t.Fatal("acted or notified in watch-only mode")
	}
}

func TestCPUSaturationDeprioritizesOnly(t *testing.T) {
	act := &fakeActuator{protected: map[int]bool{}}
	g := New(DefaultPolicy(), act, nil)
	g.Act = true
	for s := 0; s < 30; s++ {
		g.Observe(snapshot(s, 60, 1<<30, 790)) // ~99% of 8 cores, flat memory
	}
	if len(act.deprioritized) == 0 || len(act.paused) > 0 {
		t.Fatalf("deprioritized %v paused %v", act.deprioritized, act.paused)
	}
}

func TestProtectedNeverTouched(t *testing.T) {
	act := &fakeActuator{protected: map[int]bool{101: true}}
	g := New(DefaultPolicy(), act, nil)
	g.Act = true
	mem := uint64(1 << 30)
	for s := 0; s < 40; s++ {
		g.Observe(snapshot(s, 30-float64(s)*0.7, mem, 100))
		mem += 200 << 20
	}
	if len(act.paused)+len(act.deprioritized) > 0 {
		t.Fatal("acted on a protected tree")
	}
}

func TestRunawayPausesImmediately(t *testing.T) {
	act := &fakeActuator{protected: map[int]bool{}}
	g := New(DefaultPolicy(), act, nil)
	g.Act = true
	// 1%/s from 30%: the first trend estimate is already under 30s.
	mem := uint64(1 << 30)
	for s := 0; s < 10 && len(act.paused) == 0; s++ {
		g.Observe(snapshot(s, 30-float64(s), mem, 100))
		mem += 200 << 20
	}
	if len(act.paused) == 0 {
		t.Fatalf("runaway not paused; status %+v", g.Status())
	}
}

func TestNamesOffendersAndExplainsInaction(t *testing.T) {
	for _, armed := range []bool{true, false} {
		act := &fakeActuator{protected: map[int]bool{}}
		g := New(DefaultPolicy(), act, nil)
		g.Act = armed
		chrome := func(mem uint64) *monitor.Proc {
			return &monitor.Proc{PID: 900, Name: "Google Chrome Helper", Start: t0.Add(-time.Hour), Usage: proc.Usage{Mem: mem}}
		}
		var events []Event
		mem := uint64(2 << 30)
		// A non-agent process balloons while free memory collapses...
		for s := 0; s < 12; s++ {
			snap := snapshot(s, 40-3*float64(s), 1<<30, 50)
			snap.Others = []*monitor.Proc{chrome(mem)}
			events = append(events, g.Observe(snap)...)
			mem += 1 << 30
		}
		// ...then recovers.
		for s := 12; s < 90; s++ { // recovery takes a minute of ok memory
			snap := snapshot(s, 80, 1<<30, 50)
			snap.Others = []*monitor.Proc{chrome(2 << 30)}
			events = append(events, g.Observe(snap)...)
		}
		var level, quiet, recovered string
		for _, e := range events {
			switch {
			case e.Kind == EventLevel && e.Level == "critical":
				level = e.Message
			case e.Kind == EventNotice && strings.Contains(e.Message, "not acting"):
				quiet = e.Message
			case e.Kind == EventRecovered:
				recovered = e.Message
			}
		}
		for name, msg := range map[string]string{"critical level": level, "not-acting notice": quiet, "recovery": recovered} {
			if !strings.Contains(msg, "Google Chrome Helper (pid 900)") {
				t.Errorf("armed=%v: %s does not name the offender: %q", armed, name, msg)
			}
		}
		want := "not an agent tool run"
		if !armed {
			want = "guardian is off"
		}
		if !strings.Contains(quiet, want) {
			t.Errorf("armed=%v: notice %q, want it to say %q", armed, quiet, want)
		}
		if !strings.Contains(recovered, "free memory ") || !strings.ContainsAny(recovered, "▁▂▃") {
			t.Errorf("armed=%v: recovery lacks a history sparkline: %q", armed, recovered)
		}
		if !strings.Contains(recovered, "took no action") {
			t.Errorf("armed=%v: recovery %q", armed, recovered)
		}
		if len(act.paused) > 0 {
			t.Errorf("paused a non-agent process")
		}
	}
}

func TestCriticalPausesLargestWhenNothingGrows(t *testing.T) {
	act := &fakeActuator{protected: map[int]bool{}}
	g := New(DefaultPolicy(), act, nil)
	g.Act = true
	// Kernel says critical; rustc holds a steady 50GB.
	for s := 0; s < 10 && len(act.paused) == 0; s++ {
		snap := snapshot(s, 30, 50<<30, 100)
		snap.Pressure.Level = 2 // sys.PressureCritical
		g.Observe(snap)
	}
	if len(act.paused) == 0 || act.paused[0] != 101 {
		t.Fatalf("paused %v, want the tool run rooted at 101", act.paused)
	}
}

// withLeftover adds an ended chat whose agent is gone: a dev server
// (300 → 301) holding mem, idle and not growing.
func withLeftover(s *monitor.Snapshot, mem uint64) *monitor.Snapshot {
	start := t0.Add(-time.Hour)
	s.Groups = append(s.Groups, &monitor.Group{
		Key: "claude:s2", Agent: "claude", Kind: monitor.KindChat, ID: "s2", Title: "ended chat", Ended: true,
		Procs: []*monitor.Proc{
			{PID: 300, PPID: 1, Depth: 0, Name: "npm", Start: start, Usage: proc.Usage{Mem: 40 << 20}},
			{PID: 301, PPID: 300, Depth: 1, Name: "node", Start: start, Usage: proc.Usage{Mem: mem}},
		},
	})
	return s
}

// TestLeftoversGoFirst: at high memory the guardian pauses a sizeable
// leftover of an ended chat, though it isn't growing, before touching the
// live chat's growing build.
func TestLeftoversGoFirst(t *testing.T) {
	act := &fakeActuator{protected: map[int]bool{}}
	g := New(DefaultPolicy(), act, nil)
	g.Act = true
	mem := uint64(1 << 30)
	for s := 0; s < 30 && len(act.paused)+len(act.deprioritized) == 0; s++ {
		g.Observe(withLeftover(snapshot(s, 10, mem, 100), 600<<20))
		mem += 50 << 20
	}
	if len(act.deprioritized) != 0 || len(act.paused) != 2 || act.paused[0] != 300 || act.paused[1] != 301 {
		t.Fatalf("paused %v, deprioritized %v", act.paused, act.deprioritized)
	}
	iv := g.Interventions()
	if len(iv) != 1 || !strings.Contains(iv[0].Reason, "ended chat") {
		t.Fatalf("interventions %+v", iv)
	}
}

// TestSmallLeftoversAreLeftAlone: a leftover under MinLeftoverMem doesn't
// jump the queue; the growing build is handled as usual.
func TestSmallLeftoversAreLeftAlone(t *testing.T) {
	act := &fakeActuator{protected: map[int]bool{}}
	g := New(DefaultPolicy(), act, nil)
	g.Act = true
	mem := uint64(1 << 30)
	for s := 0; s < 30 && len(act.paused)+len(act.deprioritized) == 0; s++ {
		g.Observe(withLeftover(snapshot(s, 10, mem, 100), 10<<20))
		mem += 50 << 20
	}
	for _, pid := range append(act.paused, act.deprioritized...) {
		if pid == 300 || pid == 301 {
			t.Fatalf("acted on a small leftover: paused %v, deprioritized %v", act.paused, act.deprioritized)
		}
	}
	if len(act.deprioritized) == 0 {
		t.Fatal("didn't handle the growing build")
	}
}
