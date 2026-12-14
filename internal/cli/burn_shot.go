package cli

import (
	"time"

	"github.com/inferal-oss/ainspect/internal/format"
	"github.com/inferal-oss/ainspect/internal/harness"
	"github.com/inferal-oss/ainspect/internal/usage"
)

// RenderBurn draws the burn browser over the given analyses, cols by rows
// with the chat at sel (0 is the agent) selected, for screenshots.
func RenderBurn(as []*usage.Analysis, names map[string]harness.Session, at time.Time, since time.Duration, sel, cols, rows int) string {
	m := &burnModel{since: format.Since{Span: since}, width: cols, height: rows, watching: true}
	m.Update(burnLoaded{as: as, names: names, at: at})
	for range sel {
		m.move(1)
	}
	return m.render()
}
