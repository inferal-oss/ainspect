package codex

import (
	"testing"

	"github.com/inferal-oss/ainspect/internal/harness"
)

func TestHosts(t *testing.T) {
	h := New(t.TempDir())
	cases := []struct {
		exe   string
		args  []string
		kind  string
		label string
	}{
		{"/opt/homebrew/bin/codex", []string{"codex", "-c", "x=y", "app-server", "--listen"}, harness.KindHost, "codex app-server"},
		{"/opt/homebrew/bin/codex", []string{"codex"}, harness.KindHost, "codex tui"},
		{"/Applications/ChatGPT.app/Contents/Frameworks/Codex Helper.app/Contents/MacOS/Codex Helper", nil, harness.KindApp, "ChatGPT.app"},
	}
	for _, c := range cases {
		got := h.Host(harness.Process{Exe: c.exe, Args: c.args})
		if got == nil || got.Kind != c.kind || got.Label != c.label {
			t.Errorf("%s %v: %+v", c.exe, c.args, got)
		}
	}
	if h.Host(harness.Process{Exe: "/bin/zsh"}) != nil {
		t.Error("zsh is not a codex host")
	}
}
