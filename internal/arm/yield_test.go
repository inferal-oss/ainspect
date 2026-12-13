package arm

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeYield(t *testing.T, home string, holder string, pid int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(home, "guardian"), 0o700); err != nil {
		t.Fatal(err)
	}
	b := fmt.Sprintf(`{"holder":%q,"process":{"pid":%d,"start":"s"},"since":"2026-12-12T00:00:00Z"}`, holder, pid)
	if err := os.WriteFile(filepath.Join(home, "guardian", "yield.json"), []byte(b), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestYieldState(t *testing.T) {
	home := t.TempDir()
	if h, pid := readYield(home); h != "" || pid != 0 {
		t.Fatalf("yield without a record: %q %d", h, pid)
	}
	writeYield(t, home, "ainspect", os.Getpid())
	h, pid := readYield(home)
	g := Guardian{Running: true, Mode: "act", YieldedTo: h, YieldPID: pid}
	if !g.YieldedToUs() || g.Acting() {
		t.Fatalf("yielded to us: %+v", g)
	}
	// A holder that no longer runs doesn't count.
	writeYield(t, home, "gone", 1<<30)
	if h, pid := readYield(home); h != "" || pid != 0 {
		t.Fatalf("dead holder counted: %q %d", h, pid)
	}
}

// TestTakeOverAndHandBack runs a fake arm that records its arguments.
func TestTakeOverAndHandBack(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "args")
	script := "#!/bin/sh\necho \"$@\" >> " + log + "\n"
	if err := os.WriteFile(filepath.Join(dir, "arm"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	p := &Peer{home: "/arm-home"}
	if err := p.TakeOver(); err != nil {
		t.Fatal(err)
	}
	if err := p.HandBack(); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(log)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	me := fmt.Sprint(os.Getpid())
	if len(lines) != 2 ||
		!strings.HasPrefix(lines[0], "--home /arm-home guardian yield --holder ainspect --pid "+me) ||
		lines[1] != "--home /arm-home guardian yield --release --pid "+me {
		t.Fatalf("arm was run with %q", lines)
	}
}

func TestTakeOverExplainsOldARM(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\necho 'unknown guardian action \"yield\"; use arm guardian --help' >&2\nexit 2\n"
	if err := os.WriteFile(filepath.Join(dir, "arm"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	err := (&Peer{home: "/arm-home"}).TakeOver()
	if err == nil || !strings.Contains(err.Error(), "update ARM") {
		t.Fatalf("got %v", err)
	}
}
