package guardian

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inferal-oss/ainspect/internal/monitor"
)

// pauseOnce drives a runaway until the guardian pauses it; it returns the
// next second.
func pauseOnce(t *testing.T, g *Guardian, act *fakeActuator, from int) int {
	t.Helper()
	mem := uint64(1 << 30)
	for s := from; s < from+15; s++ {
		g.Observe(snapshot(s, 30-float64(s-from), mem, 100))
		mem += 200 << 20
		if len(act.paused) > 0 {
			return s + 1
		}
	}
	t.Fatalf("never paused; status %+v", g.Status())
	return 0
}

func recover(g *Guardian, from, seconds int) int {
	for s := from; s < from+seconds; s++ {
		g.Observe(snapshot(s, 70, 1<<30, 50))
	}
	return from + seconds
}

func TestAutoResumeAfterRecovery(t *testing.T) {
	act := &fakeActuator{protected: map[int]bool{}}
	g := New(DefaultPolicy(), act, nil)
	g.Act = true
	s := pauseOnce(t, g, act, 0)

	// Not after a brief dip: memory must stay ok for Recover.
	s = recover(g, s, 30)
	if len(act.resumed) != 0 {
		t.Fatal("resumed before memory stayed ok for a minute")
	}
	s = recover(g, s, 40)
	if len(act.resumed) == 0 || len(g.Interventions()) != 0 {
		t.Fatalf("not resumed after recovery: resumed %v, active %d", act.resumed, len(g.Interventions()))
	}

	// The same run blows up again: paused again, and this time it sticks.
	act.paused = nil
	s = pauseOnce(t, g, act, s)
	ivs := g.Interventions()
	if len(ivs) != 1 || !ivs[0].Sticky {
		t.Fatalf("second pause not sticky: %+v", ivs)
	}
	before := len(act.resumed)
	recover(g, s, 90)
	if len(act.resumed) != before || len(g.Interventions()) != 1 {
		t.Fatal("a sticky pause was resumed automatically")
	}
}

func TestOwnerStoppedProcessesAreNotTaken(t *testing.T) {
	act := &fakeActuator{protected: map[int]bool{}}
	g := New(DefaultPolicy(), act, nil)
	g.Act = true
	mem := uint64(1 << 30)
	for s := 0; s < 15 && len(act.paused) == 0; s++ {
		snap := snapshot(s, 30-float64(s), mem, 100)
		snap.Groups[0].Procs[2].Stopped = true // the user already stopped rustc
		g.Observe(snap)
		mem += 200 << 20
	}
	if len(act.paused) == 0 {
		t.Fatal("never paused")
	}
	for _, pid := range act.paused {
		if pid == 102 {
			t.Fatal("recorded a process its owner had stopped; resuming would resume it")
		}
	}
}

func TestUnknownPressureNeverActs(t *testing.T) {
	act := &fakeActuator{protected: map[int]bool{}}
	g := New(DefaultPolicy(), act, nil)
	g.Act = true
	mem := uint64(1 << 30)
	for s := 0; s < 30; s++ {
		snap := snapshot(s, 0, mem, 790) // reads as 0% free...
		snap.Pressure.Known = false      // ...because it couldn't be read
		g.Observe(snap)
		mem += 200 << 20
	}
	if len(act.paused)+len(act.deprioritized) > 0 || !g.Status().Unknown {
		t.Fatalf("acted on unknown pressure: paused %v, deprioritized %v", act.paused, act.deprioritized)
	}
}

func TestHourlyBudget(t *testing.T) {
	act := &fakeActuator{protected: map[int]bool{}}
	p := DefaultPolicy()
	p.Budget = 1
	g := New(p, act, nil)
	g.Act = true
	s := pauseOnce(t, g, act, 0)
	g.Restore(g.Interventions()[0].ID)
	g.exempt = map[ProcRef]time.Time{} // let it be eligible again
	act.paused = nil
	mem := uint64(8 << 30)
	for ; s < 40; s++ {
		g.Observe(snapshot(s, 4, mem, 100))
		mem += 200 << 20
	}
	if len(act.paused) != 0 {
		t.Fatal("acted beyond the hourly budget")
	}
	found := false
	for _, e := range g.Events() {
		found = found || strings.Contains(e.Message, "budget")
	}
	if !found {
		t.Fatal("did not explain that the budget was used up")
	}
}

type fakePeer struct {
	acting  bool
	claimed map[int]bool
}

func (p fakePeer) State() (string, bool) { return "ARM's guardian", p.acting }
func (p fakePeer) Claimed() map[int]bool { return p.claimed }

func TestDefersToPeerGuardian(t *testing.T) {
	act := &fakeActuator{protected: map[int]bool{}}
	g := New(DefaultPolicy(), act, nil)
	g.Act = true
	// ARM is acting and already froze the build (pids 101, 102).
	g.Peer = fakePeer{acting: true, claimed: map[int]bool{101: true, 102: true}}
	mem := uint64(1 << 30)
	for s := 0; s < 20; s++ {
		g.Observe(snapshot(s, 30-float64(s), mem, 100))
		mem += 200 << 20
	}
	if len(act.paused)+len(act.deprioritized) > 0 {
		t.Fatalf("acted on processes ARM is handling: %v %v", act.paused, act.deprioritized)
	}
	if act.notes != 0 {
		t.Fatalf("sent %d level notifications while ARM, which notifies, was acting", act.notes)
	}
	if g.Status().Peer == "" {
		t.Fatal("status doesn't mention the peer")
	}
}

func TestIntentJournaledBeforeActing(t *testing.T) {
	act := &fakeActuator{protected: map[int]bool{}, failPause: true}
	log := OpenLog(filepath.Join(t.TempDir(), "g.jsonl"))
	g := New(DefaultPolicy(), act, log)
	g.Act = true
	mem := uint64(1 << 30)
	for s := 0; s < 15; s++ {
		g.Observe(snapshot(s, 30-float64(s), mem, 100))
		mem += 200 << 20
	}
	events, active, _ := log.Replay(0)
	var kinds []string
	for _, e := range events {
		if e.Intervention != nil {
			kinds = append(kinds, e.Kind)
		}
	}
	// The pause was recorded before it was attempted, then closed by its
	// failure, so nothing is left active to "restore".
	if strings.Join(kinds, ",") == "" || !strings.HasPrefix(strings.Join(kinds, ","), "pause,error") || len(active) != 0 {
		t.Fatalf("journal %v, active %d", kinds, len(active))
	}
}

var _ = monitor.KindChat
