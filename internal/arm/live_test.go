package arm

import (
	"os"
	"testing"
)

// TestLive prints what ainspect sees of this machine's ARM (developer check).
func TestLive(t *testing.T) {
	if os.Getenv("AINSPECT_LIVE") == "" {
		t.Skip("set AINSPECT_LIVE=1")
	}
	p := NewPeer()
	g, found := p.Status()
	name, acting := p.State()
	t.Logf("home %s · installed %v · mode %s · role %s · backend running %v · %s acting %v · claimed %d",
		g.Home, found, g.Mode, g.Role, g.Running, name, acting, len(p.Claimed()))
}

// TestLiveTakeOver takes over from and hands back to a real ARM CLI in a
// throwaway home (developer check): AINSPECT_ARM_BIN=/path/to/dir-with-arm.
func TestLiveTakeOver(t *testing.T) {
	dir := os.Getenv("AINSPECT_ARM_BIN")
	if dir == "" {
		t.Skip("set AINSPECT_ARM_BIN")
	}
	t.Setenv("PATH", dir)
	home := t.TempDir()
	p := &Peer{home: home}
	if err := p.TakeOver(); err != nil {
		t.Fatal(err)
	}
	if h, pid := readYield(home); h != "ainspect" || pid != os.Getpid() {
		t.Fatalf("after take over: %q %d", h, pid)
	}
	if err := p.HandBack(); err != nil {
		t.Fatal(err)
	}
	if h, _ := readYield(home); h != "" {
		t.Fatalf("still yielded to %q", h)
	}
}
