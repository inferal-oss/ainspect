package usage

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inferal-oss/ainspect/internal/harness"
)

// testParser reads "<unix seconds> <tokens>" lines; "L <pct>" reports a
// limit at the time of the previous line.
func testParser(line []byte, state *string) (*harness.UsageEvent, []harness.Limit) {
	f := strings.Fields(string(line))
	if len(f) != 2 {
		return nil, nil
	}
	if f[0] == "L" {
		var pct float64
		_, _ = fmtSscan(f[1], &pct)
		return nil, []harness.Limit{{Account: "x", Name: "weekly", Window: Weekly,
			Points: []harness.LimitPoint{{Time: time.Unix(int64(len(*state)), 0), UsedPct: pct}}}}
	}
	var sec, n int64
	_, _ = fmtSscan(f[0], &sec)
	_, _ = fmtSscan(f[1], &n)
	*state += "."
	return &harness.UsageEvent{Time: time.Unix(sec, 0), Model: "m", Output: n}, nil
}

func TestLogsFollowAndCache(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "s1.jsonl")
	session := func(p string) string { return strings.TrimSuffix(filepath.Base(p), ".jsonl") }
	total := func(l *Logs) (n int64) {
		for _, e := range l.Events(time.Unix(0, 0)) {
			n += e.Output
		}
		return n
	}

	write := func(s string, flag int) {
		f, err := os.OpenFile(path, flag|os.O_WRONLY|os.O_CREATE, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		f.WriteString(s)
		f.Close()
	}
	write("60 1\n61 2\n120 4\n12", os.O_TRUNC)
	l := OpenLogs("test", 1)
	l.Update([]string{path}, Source{Session: session, Parse: testParser})
	if n := total(l); n != 7 {
		t.Fatalf("total %d, want 7 (the partial line waits)", n)
	}
	if evs := l.Events(time.Unix(0, 0)); len(evs) != 2 || evs[0].Session != "s1" {
		t.Fatalf("events %+v, want two minutes of s1", evs)
	}
	write("0 8\nL 5\n", os.O_APPEND)
	l.Update([]string{path}, Source{Session: session, Parse: testParser})
	if n := total(l); n != 15 {
		t.Fatalf("total %d after append, want 15", n)
	}
	if lims := l.Limits(); len(lims) != 1 || lims[0].Points[0].UsedPct != 5 {
		t.Fatalf("limits %+v", lims)
	}
	if err := l.Save(); err != nil {
		t.Fatal(err)
	}

	// A restart reads only what was appended since.
	l2 := OpenLogs("test", 1)
	write("180 16\n", os.O_APPEND)
	l2.Update([]string{path}, Source{Session: session, Parse: testParser})
	if n := total(l2); n != 31 {
		t.Fatalf("total %d after restart, want 31", n)
	}
	// Another parser version starts over.
	if n := total(OpenLogs("test", 2)); n != 0 {
		t.Fatalf("total %d from a stale cache, want 0", n)
	}

	// A replaced file is read again from the start.
	os.Remove(path)
	write("60 100\n", os.O_TRUNC)
	l2.Update([]string{path}, Source{Session: session, Parse: testParser})
	if n := total(l2); n != 100 {
		t.Fatalf("total %d after replacement, want 100", n)
	}
}

func fmtSscan(s string, v any) (int, error) { return fmt.Sscan(s, v) }
