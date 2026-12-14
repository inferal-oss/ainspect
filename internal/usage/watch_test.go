package usage

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/inferal-oss/ainspect/internal/harness"
)

type watchedHarness struct {
	harness.Harness
	paths func() []string
}

func (h watchedHarness) UsagePaths() []string { return h.paths() }

type unwatched struct{ harness.Harness }

func (unwatched) Usage(context.Context, time.Time) []harness.UsageEvent { return nil }

func TestFollowerPaths(t *testing.T) {
	dir := t.TempDir()
	day := filepath.Join(dir, "2026", "12", "14")
	if err := os.MkdirAll(day, 0o755); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(day, "a.jsonl")
	if err := os.WriteFile(log, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f := NewFollower("test", 1, Source{Patterns: []string{filepath.Join(dir, "*", "*", "*", "*.jsonl")}})
	got := f.Paths(time.Now().Add(-time.Hour))
	// The day's log and where the wildcards start, not the directories
	// in between (each would hold a file open per entry on macOS).
	if !slices.Equal(got, []string{dir, log}) {
		t.Errorf("Paths %v, want %v", got, []string{dir, log})
	}
}

func TestWatch(t *testing.T) {
	dir := t.TempDir()
	tr := &Tracker{hs: []harness.Harness{watchedHarness{paths: func() []string { return []string{dir} }}}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	changed := make(chan struct{}, 8)
	if !tr.Watch(ctx, 0, func() { changed <- struct{}{} }) {
		t.Fatal("not watching")
	}
	// Many writes in a burst are one change.
	for i := range 5 {
		if err := os.WriteFile(filepath.Join(dir, "a.jsonl"), []byte{byte('0' + i)}, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-changed:
	case <-time.After(10 * time.Second):
		t.Fatal("no change reported")
	}
	select {
	case <-changed:
		t.Error("a burst reported twice")
	case <-time.After(watchDelay + time.Second):
	}

	// A harness whose usage can't be watched (a plugin's) is polled.
	some := &Tracker{hs: []harness.Harness{watchedHarness{paths: func() []string { return []string{dir} }}, unwatched{}}}
	if some.Watch(ctx, 0, func() {}) {
		t.Error("all watched, with a plugin's usage among them")
	}
}
