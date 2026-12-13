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
	open, recent, err := sc.Poll(now, 2*time.Minute)
	if err != nil || !open || !recent {
		t.Fatalf("fresh call: open=%v recent=%v err=%v", open, recent, err)
	}

	// An appended answer closes it: only the new line is read.
	appendLines(piResult("c1"))
	if open, recent, err = sc.Poll(now, 2*time.Minute); err != nil || open || recent {
		t.Fatalf("answered call: open=%v recent=%v err=%v", open, recent, err)
	}

	// An old open call is not recent: more likely abandoned than running.
	write(piCall("c2", "bash", now.Add(-time.Hour)))
	if open, recent, err = sc.Poll(now, 2*time.Minute); err != nil || !open || recent {
		t.Fatalf("old call: open=%v recent=%v err=%v", open, recent, err)
	}

	// A partial trailing line is left for the next read: it may still be
	// being written. The result below is incomplete, so c2 stays open.
	half := piResult("c2")
	appendLines(half[:len(half)-1])
	if open, _, err = sc.Poll(now, 2*time.Minute); err != nil || !open {
		t.Fatalf("partial line consumed: open=%v err=%v", open, err)
	}
	// Completing the line consumes it, and c2 closes.
	appendLines("\n")
	if open, _, err = sc.Poll(now, 2*time.Minute); err != nil || open {
		t.Fatalf("completed line not consumed: open=%v err=%v", open, err)
	}

	if _, err := Scan("nope", path); err == nil {
		t.Error("unknown format: want error")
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
	open, recent, err := sc.Poll(now, 2*time.Minute)
	if err != nil || !open || !recent {
		t.Fatalf("tail scan: open=%v recent=%v err=%v", open, recent, err)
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
	if open, _, err = sc2.Poll(now, 2*time.Minute); err != nil || open {
		t.Fatalf("old call in tail scan: open=%v err=%v", open, err)
	}
}
