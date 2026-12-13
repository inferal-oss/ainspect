package tail

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestFollowAndLoadEarlier(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")
	var all []string
	var b strings.Builder
	for i := range 1000 {
		line := fmt.Sprintf("line %04d %s", i, strings.Repeat("x", i%37))
		all = append(all, line)
		b.WriteString(line + "\n")
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	f, err := Open(path, 2000)
	if err != nil {
		t.Fatal(err)
	}
	got := f.Lines()
	if len(got) == 0 || !slices.Equal(got, all[len(all)-len(got):]) {
		t.Fatalf("tail window wrong: first %q", got[0])
	}

	// Append a line in two writes; the half line must not show early.
	fd, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	fd.WriteString("new li")
	if n, _ := f.Poll(); n != 0 {
		t.Fatal("partial line surfaced")
	}
	fd.WriteString("ne\n")
	fd.Close()
	if n, _ := f.Poll(); n != 1 || f.Lines()[len(f.Lines())-1] != "new line" {
		t.Fatalf("follow failed: %q", f.Lines()[len(f.Lines())-1])
	}
	all = append(all, "new line")

	// Walk back to the start in small, line-splitting chunks.
	for !f.AtStart() {
		if _, err := f.LoadEarlier(777); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(f.Lines(), all) {
		t.Fatalf("reassembled %d lines, want %d; first %q", len(f.Lines()), len(all), f.Lines()[0])
	}
}
