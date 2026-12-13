package transcript

import (
	"os"
	"testing"
)

// TestLiveTranscripts parses real transcripts when AINSPECT_TRANSCRIPTS
// names them as "agent=path,agent=path" (developer smoke test).
func TestLiveTranscripts(t *testing.T) {
	spec := os.Getenv("AINSPECT_TRANSCRIPTS")
	if spec == "" {
		t.Skip("set AINSPECT_TRANSCRIPTS to run")
	}
	for _, item := range splitList(spec) {
		agent, path := item[0], item[1]
		tr, err := Open(agent, path)
		if err != nil {
			t.Fatal(err)
		}
		before := len(tr.Entries())
		tr.LoadEarlier()
		counts := map[string]int{}
		for _, e := range tr.Entries() {
			counts[e.Kind]++
		}
		t.Logf("%s: %d entries (+%d earlier) %v", agent, len(tr.Entries()), len(tr.Entries())-before, counts)
		es := tr.Entries()
		for _, e := range es[max(len(es)-6, 0):] {
			txt := e.Text
			if len(txt) > 100 {
				txt = txt[:100]
			}
			t.Logf("  %s %-9s %-10s %q", e.Time.Format("15:04:05"), e.Kind, e.Title, txt)
		}
	}
}

func splitList(s string) [][2]string {
	var out [][2]string
	start := 0
	for i := 0; i <= len(s); i++ {
		if i == len(s) || s[i] == ',' {
			item := s[start:i]
			for j := 0; j < len(item); j++ {
				if item[j] == '=' {
					out = append(out, [2]string{item[:j], item[j+1:]})
					break
				}
			}
			start = i + 1
		}
	}
	return out
}
