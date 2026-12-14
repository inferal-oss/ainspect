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
