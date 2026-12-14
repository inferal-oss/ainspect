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
	// The day's log, its directory and those above it up to where the
	// wildcards start, where a new day's directory appears.
	for _, want := range []string{dir, filepath.Join(dir, "2026"), filepath.Join(dir, "2026", "12"), day, log} {
		if !slices.Contains(got, want) {
			t.Errorf("Paths lacks %s: %v", want, got)
		}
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

	none := &Tracker{hs: []harness.Harness{watchedHarness{paths: func() []string { return nil }}}}
	if none.Watch(ctx, 0, func() {}) {
		t.Error("watching nothing")
	}
}
