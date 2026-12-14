package plugin

import (
	"context"
	"sync"
	"time"

	"github.com/inferal-oss/ainspect/internal/harness"
	"github.com/inferal-oss/ainspect/internal/usage"
)

// limitHistory keeps each limit's answers, so the history grows as
// ainspect polls.
type limitHistory struct {
	mu     sync.Mutex
	byName map[string]*harness.Limit // by account and name
}

// Usage runs "usage <since>" for plugins that declare it.
func (h *Harness) Usage(ctx context.Context, since time.Time) []harness.UsageEvent {
	if !h.p.Desc.Usage {
		return nil
	}
	var out struct {
		Usage []UsageEvent `json:"usage"`
	}
	if err := h.p.run(ctx, "usage", 10*time.Second, &out, since.UTC().Format(time.RFC3339)); err != nil {
		return nil
	}
	evs := make([]harness.UsageEvent, 0, len(out.Usage))
	for _, e := range out.Usage {
		evs = append(evs, harness.UsageEvent{Session: e.Session, Time: e.Time, Model: e.Model, Input: e.Input,
			CacheWrite: e.CacheWrite, CacheRead: e.CacheRead, Output: e.Output, Cost: e.Cost,
			Context: e.Context, ContextWindow: e.ContextWindow, Parent: e.Parent, Steps: e.Steps, Kind: e.Kind, Repeats: e.Repeats,
			ContextTotal: e.Context * max(e.Steps, 1), Large: e.Context > usage.LargeContext})
	}
	return evs
}

// Limits runs "limits" for plugins that declare it, keeping each limit's
// earlier answers as its history.
func (h *Harness) Limits(ctx context.Context) ([]harness.Limit, error) {
	if !h.p.Desc.Limits {
		return nil, nil
	}
	var out struct {
		Limits []Limit `json:"limits"`
	}
	err := h.p.run(ctx, "limits", 10*time.Second, &out)
	lh := &h.limits
	lh.mu.Lock()
	defer lh.mu.Unlock()
	if lh.byName == nil {
		lh.byName = map[string]*harness.Limit{}
	}
	now := time.Now()
	for _, l := range out.Limits {
		lim := harness.Limit{Account: l.Account, Name: l.Name, Window: time.Duration(l.Window) * time.Second,
			ResetsAt: l.ResetsAt, Model: l.Model, External: l.External}
		if lim.Account == "" {
			lim.Account = h.Name()
		}
		k := lim.Account + "\x00" + lim.Name
		if cur := lh.byName[k]; cur != nil {
			lim.Points = cur.Points
		}
		lim.Points = append(lim.Points, harness.LimitPoint{Time: now, UsedPct: l.UsedPct})
		if n := len(lim.Points); n > 2000 {
			lim.Points = lim.Points[n-2000:]
		}
		lh.byName[k] = &lim
	}
	res := make([]harness.Limit, 0, len(lh.byName))
	for _, l := range lh.byName {
		cp := *l
		cp.Points = append([]harness.LimitPoint(nil), l.Points...)
		res = append(res, cp)
	}
	return res, err
}
