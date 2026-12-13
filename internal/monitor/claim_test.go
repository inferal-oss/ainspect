package monitor

import (
	"testing"

	"github.com/inferal-oss/ainspect/internal/harness"
)

// TestClaimSkipsInitAncestors covers the claim walk's boundary: a tool
// run reparented under systemd --user (a subreaper taking in orphans) has
// an ancestor whose environment is unreadable (dumpable=0), which looks
// like the hidden shell the claim pass repairs on macOS. An init system,
// or a process whose image cannot be read at all, is never a shell in the
// chat's chain and must not be claimed for it — claiming one would pull
// its whole subtree into the chat. An orphaned shell, by contrast, is
// claimable: it is the chat's tool shell, reparented.
func TestClaimSkipsInitAncestors(t *testing.T) {
	tab := newTable()
	// A tool run under systemd --user.
	tab.add(10, 1, "/usr/lib/systemd/systemd", true, nil)
	tab.add(11, 10, "/bin/bash", false, map[string]string{"ROOTY_SESSION": "S"})
	// The same daemon as it really looks: dumpable=0 hides its image too.
	tab.add(20, 1, "", true, nil)
	tab.add(21, 20, "/bin/bash", false, map[string]string{"ROOTY_SESSION": "T"})
	// An orphaned shell is still claimable.
	tab.add(30, 1, "/bin/zsh", true, nil)
	tab.add(31, 30, "/bin/bash", false, map[string]string{"ROOTY_SESSION": "U"})

	s := NewSamplerWith([]harness.Harness{rootHarness()})
	got := attribute(s, tab)
	want := map[int]string{
		10: "", 11: "rooty:S",
		20: "", 21: "rooty:T",
		30: "rooty:U", 31: "rooty:U",
	}
	for pid, w := range want {
		if got[pid] != w {
			t.Errorf("pid %d (%s): owner %q, want %q", pid, tab.infos[pid].Name, got[pid], w)
		}
	}
}
