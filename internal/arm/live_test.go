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
