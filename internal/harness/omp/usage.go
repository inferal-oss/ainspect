package omp

import (
	"context"
	"time"

	"github.com/inferal-oss/ainspect/internal/harness"
)

// Usage reports each session's token usage and cost; omp records them
// the way pi does.
func (h *Harness) Usage(_ context.Context, since time.Time) []harness.UsageEvent {
	return h.usage.Usage(since)
}

// UsagePaths lists the logs to watch for new usage.
func (h *Harness) UsagePaths() []string { return h.usage.Paths(time.Now().Add(-time.Hour)) }
