package pi

import "testing"

func TestParseUsage(t *testing.T) {
	line := `{"type":"message","id":"m1","timestamp":"2026-12-13T10:00:00.000Z","message":{"role":"assistant","model":"claude-sonnet-4-5",` +
		`"usage":{"input":12,"output":340,"cacheRead":20000,"cacheWrite":500,"totalTokens":20852,"cost":{"total":0.0123}}}}`
	e, _ := ParseUsage([]byte(line), nil)
	if e == nil || e.Input != 12 || e.Output != 340 || e.CacheRead != 20000 || e.CacheWrite != 500 ||
		e.Context != 20512 || e.Cost != 0.0123 || e.Model != "claude-sonnet-4-5" || e.Time.IsZero() {
		t.Fatalf("usage %+v", e)
	}
	user := `{"type":"message","timestamp":"2026-12-13T10:00:00Z","message":{"role":"user","content":"usage"}}`
	if e, _ := ParseUsage([]byte(user), nil); e != nil {
		t.Fatalf("user message made usage %+v", e)
	}
	if got := SessionOf("/s/--tmp--/2026-12-13T10-00-00-000Z_0198abcd.jsonl"); got != "0198abcd" {
		t.Errorf("session %q", got)
	}
}
