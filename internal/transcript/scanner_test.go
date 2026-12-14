package transcript

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func piCall(id, name string, ts time.Time) string {
	return `{"type":"message","timestamp":"` + ts.Format(time.RFC3339Nano) +
		`","message":{"role":"assistant","content":[{"type":"toolCall","id":"` + id +
		`","name":"` + name + `","arguments":{}}]}}` + "\n"
}

func piResult(id string) string {
	return `{"type":"message","timestamp":"` + time.Now().Format(time.RFC3339Nano) +
		`","message":{"role":"toolResult","toolCallId":"` + id + `","toolName":"bash","content":"ok"}}` + "\n"
}

func TestScanner(t *testing.T) {
	now := time.Now()
	path := filepath.Join(t.TempDir(), "s.jsonl")
	write := func(lines ...string) {
		t.Helper()
		os.Remove(path) // a new inode: the scanner starts over
		if err := os.WriteFile(path, []byte(strings.Join(lines, "")), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	appendLines := func(lines ...string) {
		t.Helper()
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString(strings.Join(lines, "")); err != nil {
			t.Fatal(err)
		}
	}

	// A call made moments ago and not yet answered is open and recent.
	write(piCall("c1", "bash", now.Add(-10*time.Second)))
	sc, err := Scan("pi", path)
	if err != nil {
		t.Fatal(err)
	}
	st, err := sc.Poll(now, 2*time.Minute)
	if err != nil || !st.Open || !st.Recent || st.Last != Tool {
		t.Fatalf("fresh call: %+v err=%v", st, err)
	}

	// An appended answer closes it: only the new line is read.
	appendLines(piResult("c1"))
	if st, err = sc.Poll(now, 2*time.Minute); err != nil || st.Open || st.Recent || st.Last != Result {
		t.Fatalf("answered call: %+v err=%v", st, err)
	}

	// An old open call is not recent: more likely abandoned than running.
	write(piCall("c2", "bash", now.Add(-time.Hour)))
	if st, err = sc.Poll(now, 2*time.Minute); err != nil || !st.Open || st.Recent {
		t.Fatalf("old call: %+v err=%v", st, err)
	}

	// A partial trailing line is left for the next read: it may still be
	// being written. The result below is incomplete, so c2 stays open.
	half := piResult("c2")
	appendLines(half[:len(half)-1])
	if st, err = sc.Poll(now, 2*time.Minute); err != nil || !st.Open {
		t.Fatalf("partial line consumed: %+v err=%v", st, err)
	}
	// Completing the line consumes it, and c2 closes.
	appendLines("\n")
	if st, err = sc.Poll(now, 2*time.Minute); err != nil || st.Open {
		t.Fatalf("completed line not consumed: %+v err=%v", st, err)
	}

	if _, err := Scan("nope", path); err == nil {
		t.Error("unknown format: want error")
	}
}

func TestScannerCodexTurns(t *testing.T) {
	now := time.Now()
	path := filepath.Join(t.TempDir(), "s.jsonl")
	write := func(lines ...string) {
		t.Helper()
		os.Remove(path) // a new inode: the scanner starts over
		if err := os.WriteFile(path, []byte(strings.Join(lines, "")), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	appendLines := func(lines ...string) {
		t.Helper()
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString(strings.Join(lines, "")); err != nil {
			t.Fatal(err)
		}
	}
	event := func(kind string, ts time.Time) string {
		return `{"type":"event_msg","timestamp":"` + ts.Format(time.RFC3339Nano) +
			`","payload":{"type":"` + kind + `"}}` + "\n"
	}
	comment := `{"type":"response_item","timestamp":"` + now.Add(-30*time.Second).Format(time.RFC3339Nano) +
		`","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"I'll run the tests now"}]}}` + "\n"

	// Mid-turn: commentary is the last entry, but the turn is in
	// progress — a chat commenting between tool calls is working.
	write(event("task_started", now.Add(-time.Minute)), comment)
	sc, err := Scan("codex", path)
	if err != nil {
		t.Fatal(err)
	}
	st, err := sc.Poll(now, 2*time.Minute)
	if err != nil || st.Turn != "start" || st.Last != Assistant {
		t.Fatalf("mid-turn: %+v err=%v", st, err)
	}

	// The turn-end event bounds the turn: the commentary no longer
	// reads as a finished turn.
	appendLines(event("task_complete", now))
	if st, err = sc.Poll(now, 2*time.Minute); err != nil || st.Turn != "end" || st.Last != Assistant {
		t.Fatalf("turn end: %+v err=%v", st, err)
	}
}

func TestScannerCodexLongTurn(t *testing.T) {
	now := time.Now()
	path := filepath.Join(t.TempDir(), "s.jsonl")
	msg := func(role, text string, ts time.Time) string {
		return `{"type":"response_item","timestamp":"` + ts.Format(time.RFC3339Nano) +
			`","payload":{"type":"message","role":"` + role +
			`","content":[{"type":"input_text","text":"` + text + `"}]}}` + "\n"
	}
	oneMB := strings.Repeat("x", 1<<20)

	// A turn whose boundary sits below the tail window: the first scan
	// reads only the last four megabytes, and must search backwards for
	// the boundary. The marker inside the filler text is not a boundary:
	// the search rejects it and keeps going back.
	var b strings.Builder
	b.WriteString(`{"type":"event_msg","timestamp":"` + now.Add(-time.Hour).Format(time.RFC3339Nano) + `","payload":{"type":"task_started"}}` + "\n")
	b.WriteString(msg("user", "the task_started event said nothing "+oneMB, now.Add(-50*time.Minute)))
	for i := 0; i < 4; i++ {
		b.WriteString(msg("user", oneMB, now.Add(-40*time.Minute)))
	}
	b.WriteString(msg("assistant", "commentary mid-turn", now.Add(-time.Minute)))
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	sc, err := Scan("codex", path)
	if err != nil {
		t.Fatal(err)
	}
	st, err := sc.Poll(now, 2*time.Minute)
	if err != nil || st.Turn != "start" || st.Last != Assistant {
		t.Fatalf("long turn: %+v err=%v", st, err)
	}
}

func TestScannerTailWindow(t *testing.T) {
	now := time.Now()
	path := filepath.Join(t.TempDir(), "s.jsonl")
	filler := strings.Repeat("x", 1<<20) + "\n"
	big := strings.Repeat(filler, 4) // past the four megabyte window

	// An open call near the end of a long file is found: the tail window
	// holds it.
	if err := os.WriteFile(path, []byte(big+piCall("new", "bash", now.Add(-time.Second))), 0o644); err != nil {
		t.Fatal(err)
	}
	sc, err := Scan("pi", path)
	if err != nil {
		t.Fatal(err)
	}
	st, err := sc.Poll(now, 2*time.Minute)
	if err != nil || !st.Open || !st.Recent {
		t.Fatalf("tail scan: %+v err=%v", st, err)
	}

	// An open call older than the window is abandoned history, not in
	// flight: the tail scan does not read it.
	if err := os.WriteFile(path, []byte(piCall("old", "bash", now.Add(-time.Hour))+big), 0o644); err != nil {
		t.Fatal(err)
	}
	sc2, err := Scan("pi", path)
	if err != nil {
		t.Fatal(err)
	}
	if st, err = sc2.Poll(now, 2*time.Minute); err != nil || st.Open {
		t.Fatalf("old call in tail scan: %+v err=%v", st, err)
	}
}

func TestScannerCodexBoundaryNearTail(t *testing.T) {
	now := time.Now()
	path := filepath.Join(t.TempDir(), "s.jsonl")
	msg := func(text string, ts time.Time) string {
		return `{"type":"response_item","timestamp":"` + ts.Format(time.RFC3339Nano) +
			`","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"` +
			text + `"}]}}` + "\n"
	}
	oneMB := strings.Repeat("x", 1<<20)

	// The boundary sits one megabyte below the window's start: the walk
	// finds it without reading the file whole.
	var b strings.Builder
	for i := 0; i < 4; i++ {
		b.WriteString(msg(oneMB, now.Add(-time.Hour)))
	}
	b.WriteString(`{"type":"event_msg","timestamp":"` + now.Add(-5*time.Minute).Format(time.RFC3339Nano) + `","payload":{"type":"task_complete"}}` + "\n")
	for i := 0; i < 5; i++ {
		b.WriteString(msg(oneMB, now.Add(-30*time.Minute)))
	}
	b.WriteString(msg("commentary", now.Add(-time.Minute)))
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	sc, err := Scan("codex", path)
	if err != nil {
		t.Fatal(err)
	}
	st, err := sc.Poll(now, 2*time.Minute)
	if err != nil || st.Turn != "end" {
		t.Fatalf("boundary near tail: %+v err=%v", st, err)
	}
}

func TestScannerCodexBoundaryLimit(t *testing.T) {
	now := time.Now()
	path := filepath.Join(t.TempDir(), "s.jsonl")
	msg := func(text string, ts time.Time) string {
		return `{"type":"response_item","timestamp":"` + ts.Format(time.RFC3339Nano) +
			`","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"` +
			text + `"}]}}` + "\n"
	}
	oneMB := strings.Repeat("x", 1<<20)

	// No boundary anywhere in the file: the walk stops at the limit and
	// takes the turn to be in flight, because the window ends in
	// commentary.
	var b strings.Builder
	for i := 0; i < 66; i++ {
		b.WriteString(msg(oneMB, now.Add(-time.Hour)))
	}
	b.WriteString(msg("commentary mid-turn", now.Add(-time.Minute)))
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	sc, err := Scan("codex", path)
	if err != nil {
		t.Fatal(err)
	}
	st, err := sc.Poll(now, 2*time.Minute)
	if err != nil || st.Turn != "start" {
		t.Fatalf("boundary limit: %+v err=%v", st, err)
	}
}

func TestScannerCodexBoundaryStraddle(t *testing.T) {
	// A marker cut by a chunk edge: the walk runs backwards, so the
	// bytes completing it sit above the chunk just read. The offset
	// starts at three chunks, with an older task_complete above that a
	// lost straddle would fall back to.
	const chunk = 64 << 10
	prefix := `{"type":"event_msg","timestamp":"2026-12-14T16:00:00.000000000Z","payload":{"type":"`
	suffix := `"}}` + "\n"
	complete := prefix + "task_complete" + suffix
	for _, k := range []int{0, 1, 5, 11, 12, 13, 20, 200} {
		path := filepath.Join(t.TempDir(), "s.jsonl")
		// The started line's marker begins k bytes before the edge.
		lineStart := 2*chunk - k - len(prefix)
		var b strings.Builder
		b.WriteString(complete)
		b.WriteString(strings.Repeat("y", lineStart-len(complete)-1))
		b.WriteString("\n")
		b.WriteString(prefix + "task_started" + suffix)
		pad := 3*chunk + 2048 - b.Len()
		b.WriteString(strings.Repeat("z", pad-1))
		b.WriteString("\n")
		if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		s := &Scanner{path: path, parse: parseCodex, open: map[string]time.Time{}, turnEvents: true}
		s.offset = 3 * chunk
		if err := s.seekBoundary(); err != nil {
			t.Fatal(err)
		}
		if s.turn != "start" {
			t.Fatalf("marker %d bytes before the edge: turn=%q", k, s.turn)
		}
	}
}
