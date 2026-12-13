package arm

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadConfig(t *testing.T) {
	cases := map[string]string{
		"[guardian]\nenabled = true\n\n[[guardian.ladder]]\nstep = \"notify\"\n": "act", // enabled without mode
		"[guardian]\nenabled = true\nmode = \"observe\"\n":                       "observe",
		"[guardian]\nenabled = false\nmode = \"act\"\n":                          "off",
		"guardian.enabled = true\nguardian.mode = 'advise'\n":                    "advise",
		"[other]\nenabled = true\n":                                              "off",
	}
	for cfg, want := range cases {
		home := t.TempDir()
		os.WriteFile(filepath.Join(home, "config.toml"), []byte(cfg), 0o600)
		g, ok := Read(home, true)
		if !ok || g.Mode != want {
			t.Errorf("%q: mode %q, want %q", cfg, g.Mode, want)
		}
	}
	if _, ok := Read(t.TempDir(), false); ok {
		t.Error("no config.toml should mean not installed")
	}
}

func TestIsBackend(t *testing.T) {
	home := "/Users/me/Library/Application Support/arm"
	if !IsBackend("/Users/me/.local/bin/arm", []string{"arm", "--home", home, "serve", "--expect-config", "x"}, home) {
		t.Error("backend not recognised")
	}
	if IsBackend("/Users/me/.local/bin/arm", []string{"arm", "--home", home, "status"}, home) {
		t.Error("a CLI call is not the backend")
	}
	if IsBackend("/Users/me/.local/bin/arm", []string{"arm", "--home", "/other", "serve"}, home) {
		t.Error("another home's backend")
	}
}

func TestActivePIDs(t *testing.T) {
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, "guardian"), 0o700)
	journal := `{"action":{"id":"a1","step":"freeze","outcome":"applied","reversible":true,"targets":[{"pid":100},{"pid":101}]}}
{"action":{"id":"a2","step":"deprioritize","outcome":"applied","reversible":true,"targets":[{"pid":200}]}}
{"action":{"id":"a3","step":"thaw","outcome":"applied","undoes":"a2"}}
{"action":{"id":"a4","step":"deprioritize","outcome":"applied","reversible":true,"reverted_at":"2026-12-12T00:00:00Z","targets":[{"pid":300}]}}
{"action":{"id":"a5","step":"notify","outcome":"applied","targets":[{"pid":400}]}}
`
	os.WriteFile(filepath.Join(home, "guardian", "actions.jsonl"), []byte(journal), 0o600)
	got := ActivePIDs(home)
	if len(got) != 2 || !got[100] || !got[101] {
		t.Fatalf("active %v, want 100 and 101", got)
	}
}
