package antigravity

import (
	"context"
	"testing"

	"github.com/inferal-oss/ainspect/internal/harness"
)

func TestAntigravity(t *testing.T) {
	h := New()
	h.cwdOf = func(int) (string, error) { return "/src/app", nil }
	ls := "/Applications/Antigravity.app/Contents/Resources/app/extensions/antigravity/bin/language_server_macos_arm"
	cases := map[string]harness.Process{
		"antigravity agent (app)": {Exe: ls, Args: []string{ls, "--app-data-dir", "antigravity"}},
		"antigravity agent (cli)": {Exe: "/x/language_server_macos_arm", Args: []string{"x", "--app-data-dir=antigravity-cli"}},
		"agy":                     {Exe: "/Users/me/.local/bin/agy"},
		"Antigravity.app":         {Exe: "/Applications/Antigravity.app/Contents/MacOS/Electron"},
	}
	for want, p := range cases {
		if got := h.Host(p); got == nil || got.Label != want {
			t.Errorf("%s: %+v", want, got)
		}
	}
	// Another product's language server is not Antigravity's.
	if h.Host(harness.Process{Exe: "/opt/other/language_server_macos_arm", Args: []string{"x"}}) != nil {
		t.Error("claimed a foreign language server")
	}
	procs := map[int]harness.Process{9: {PID: 9, Exe: "/Users/me/.local/bin/agy", Args: []string{"agy", "--conversation", "abc-123"}}}
	s := h.Sync(context.Background(), procs)
	if len(s) != 1 || s[0].ID != "abc-123" || s[0].RootPID != 9 {
		t.Fatalf("synced %+v", s)
	}
	if d := h.Describe(context.Background(), []string{"abc-123"})["abc-123"]; d.CWD != "/src/app" || d.Title != "agy · app" {
		t.Fatalf("described %+v", d)
	}
}
