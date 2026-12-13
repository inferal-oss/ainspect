package tui

import (
	"github.com/inferal-oss/ainspect/internal/guardian"
	"github.com/inferal-oss/ainspect/internal/monitor"
)

// RenderFrames renders the top view for a sequence of snapshots, as if it
// had been running through them, and returns the final frame. It is used
// to produce the README screenshot from synthetic data; armed sets the
// guardian's state.
func RenderFrames(snaps []*monitor.Snapshot, opts Options, armed bool, w, h int) string {
	m := &model{
		opts:    opts,
		history: map[string][]float64{},
		guard:   guardian.New(guardian.DefaultPolicy(), guardian.System{}, nil),
		width:   w, height: h,
		byProject: opts.Projects,
	}
	m.guard.Act = armed
	for _, s := range snaps {
		m.ingest(s)
	}
	return m.render()
}
