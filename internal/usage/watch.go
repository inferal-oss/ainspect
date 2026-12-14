package usage

import (
	"context"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/inferal-oss/ainspect/internal/harness"
)

// watchDelay is how long after a log changes it is reported, so the
// lines written meanwhile come with it.
const watchDelay = 2 * time.Second

// Watch calls changed when a log the tracked harnesses read changes,
// shortly after and no more often than every gap: an agent at work writes
// many lines a second. It reports false when no harness's
// logs can be watched (a plugin's, say); the caller then polls. What is
// watched follows the logs: files that start being written are picked up
// at the next change, or within a minute.
func (t *Tracker) Watch(ctx context.Context, gap time.Duration, changed func()) bool {
	var ws []harness.UsageWatcher
	for _, h := range t.hs {
		if w, ok := h.(harness.UsageWatcher); ok {
			ws = append(ws, w)
		}
	}
	if len(ws) == 0 {
		return false
	}
	fw, err := fsnotify.NewWatcher()
	if err != nil {
		return false
	}
	watched := map[string]bool{}
	sync := func() {
		want := map[string]bool{}
		for _, w := range ws {
			for _, p := range w.UsagePaths() {
				want[p] = true
			}
		}
		for p := range watched {
			if !want[p] {
				_ = fw.Remove(p)
				delete(watched, p)
			}
		}
		for p := range want {
			if !watched[p] && fw.Add(p) == nil {
				watched[p] = true
			}
		}
	}
	sync()
	if len(watched) == 0 {
		_ = fw.Close()
		return false
	}
	go func() {
		defer fw.Close()
		resync := time.NewTicker(time.Minute)
		defer resync.Stop()
		quiet := time.NewTimer(0)
		<-quiet.C
		pending, last := false, time.Time{}
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-fw.Events:
				if !ok {
					return
				}
				if ev.Has(fsnotify.Chmod) && !ev.Has(fsnotify.Write) {
					continue
				}
				if !pending {
					pending = true
					quiet.Reset(max(watchDelay, gap-time.Since(last)))
				}
			case <-fw.Errors:
			case <-quiet.C:
				pending, last = false, time.Now()
				sync()
				changed()
			case <-resync.C:
				sync()
			}
		}
	}()
	return true
}
