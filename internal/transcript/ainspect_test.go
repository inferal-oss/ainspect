package transcript

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAinspectFormat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	lines := `{"time":"2026-12-12T10:00:00Z","kind":"user","text":"build it"}
{"time":"2026-12-12T10:00:01Z","kind":"tool","title":"shell","text":"make","call_id":"c1"}
{"time":"2026-12-12T10:00:05Z","kind":"result","text":"ok","call_id":"c1"}
{"kind":"bogus","text":"ignored"}
not json
{"time":"2026-12-12T10:00:06Z","kind":"assistant","text":"Built."}
`
	if err := os.WriteFile(path, []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	tr, err := Open("ainspect", path)
	if err != nil {
		t.Fatal(err)
	}
	es := tr.Entries()
	if len(es) != 4 || es[1].Kind != Tool || es[1].CallID != "c1" || es[2].Kind != Result || es[3].Text != "Built." {
		t.Fatalf("entries %+v", es)
	}
}
