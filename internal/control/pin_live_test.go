package control

import (
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/inferal-oss/ainspect/internal/proc"
)

// TestPinMovesToEfficiencyCores (macOS) runs a busy process and checks that
// pinning drops its performance-core share and unpinning restores it.
func TestPinMovesToEfficiencyCores(t *testing.T) {
	if CanPinCPUs || os.Getenv("AINSPECT_LIVE") == "" {
		t.Skip("macOS live test; set AINSPECT_LIVE=1")
	}
	cmd := exec.Command("/usr/bin/yes")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	pid := cmd.Process.Pid
	pshare := func() float64 {
		a, _ := proc.ReadUsage(pid)
		time.Sleep(1500 * time.Millisecond)
		b, _ := proc.ReadUsage(pid)
		return 100 * (b.PCoreCPU - a.PCoreCPU).Seconds() / (b.CPU - a.CPU).Seconds()
	}
	before := pshare()
	if _, err := Pin([]int{pid}, nil); err != nil {
		t.Fatal(err)
	}
	pinned := pshare()
	if _, err := Unpin([]int{pid}); err != nil {
		t.Fatal(err)
	}
	after := pshare()
	t.Logf("P-core share: before %.0f%%, pinned %.0f%%, unpinned %.0f%%", before, pinned, after)
	if pinned > 20 || after < 50 {
		t.Fatalf("pinning did not steer: %.0f%% → %.0f%% → %.0f%%", before, pinned, after)
	}
}
