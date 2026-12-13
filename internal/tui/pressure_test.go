package tui

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/inferal-oss/ainspect/internal/guardian"
)

func TestPressureHistoryMarksEvents(t *testing.T) {
	t0 := time.Now().Add(-100 * time.Second)
	log := guardian.OpenLog(filepath.Join(t.TempDir(), "g.jsonl"))
	at := func(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }
	for _, e := range []guardian.Event{
		{Time: at(50), Kind: guardian.EventDeprioritize, Message: "d"},
		{Time: at(90), Kind: guardian.EventPause, Message: "p"},
	} {
		if err := log.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	m := &model{guard: guardian.New(guardian.DefaultPolicy(), guardian.System{}, log)}
	for s := range 100 {
		m.pressHist = append(m.pressHist, pressPoint{t: at(s), used: float64(s)})
	}
	const w = 80 // 78 cells: two samples per cell covers all 100
	lines := m.pressureHistory(w, 4)
	marks := []rune(ansi.Strip(lines[len(lines)-2]))[2:]
	// Sample i is drawn at column (i - (len - 2*cells)) / 2.
	first := 100 - 2*(w-2)
	for _, c := range []struct {
		sample int
		mark   rune
	}{{50, '▾'}, {90, '■'}} {
		col := (c.sample - first) / 2
		if marks[col] != c.mark {
			t.Errorf("sample %d: column %d is %q, want %q (marks %q)", c.sample, col, marks[col], c.mark, string(marks))
		}
	}
	if !strings.Contains(ansi.Strip(lines[0]), "last 1m") {
		t.Errorf("header %q", ansi.Strip(lines[0]))
	}
}
