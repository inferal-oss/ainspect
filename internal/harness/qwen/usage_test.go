package qwen

import "testing"

func TestParseUsage(t *testing.T) {
	e, _ := parseUsage([]byte(`{"type":"assistant","timestamp":"2026-12-12T10:00:02Z","model":"qwen3-coder",`+
		`"usageMetadata":{"promptTokenCount":1000,"candidatesTokenCount":50,"cachedContentTokenCount":800,"thoughtsTokenCount":20,"totalTokenCount":1070}}`), nil)
	if e == nil || e.Input != 200 || e.CacheRead != 800 || e.Output != 70 || e.Context != 1000 || e.Model != "qwen3-coder" {
		t.Fatalf("usage %+v", e)
	}
	if e, _ := parseUsage([]byte(`{"timestamp":"2026-12-12T10:00:02Z","usageMetadata":{"totalTokenCount":900}}`), nil); e == nil || e.Input != 900 {
		t.Fatalf("total only %+v", e)
	}
}
