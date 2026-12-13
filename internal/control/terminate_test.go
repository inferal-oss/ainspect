package control

import (
	"os/exec"
	"syscall"
	"testing"
	"time"
)

func refOf(t *testing.T, pid int) Ref {
	t.Helper()
	got := withStarts([]int{pid})
	if len(got) != 1 {
		t.Fatalf("pid %d not found", pid)
	}
	return got[0]
}

func start(t *testing.T, script string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command("sh", "-c", script)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go cmd.Wait() // reap, so ended processes don't linger as zombies
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	return cmd
}

// TestTerminate ends a polite process with SIGTERM, a stopped one too
// (it is continued so it can act on the signal), and one that ignores
// SIGTERM with SIGKILL after the grace period.
func TestTerminate(t *testing.T) {
	polite := start(t, "sleep 30")
	stopped := start(t, "sleep 30")
	stubborn := start(t, `trap "" TERM; while :; do sleep 0.05; done`)
	time.Sleep(200 * time.Millisecond) // let the trap be installed
	if err := syscall.Kill(stopped.Process.Pid, syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	refs := []Ref{refOf(t, polite.Process.Pid), refOf(t, stopped.Process.Pid), refOf(t, stubborn.Process.Pid)}
	res, err := Terminate(refs, 500*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if res.Killed < 1 || res.Ended < 2 || res.Left != 0 {
		t.Fatalf("result %+v", res)
	}
	if left := live(refs); len(left) != 0 {
		t.Fatalf("still running: %v", left)
	}
}

// TestTerminateSkipsReusedPID never signals a PID whose start time no
// longer matches.
func TestTerminateSkipsReusedPID(t *testing.T) {
	cmd := start(t, "sleep 30")
	r := refOf(t, cmd.Process.Pid)
	r.Start = r.Start.Add(-time.Hour) // as if the PID had been reused
	res, err := Terminate([]Ref{r}, 100*time.Millisecond)
	if err != nil || res.Ended+res.Killed != 0 {
		t.Fatalf("signalled a reused pid: %+v %v", res, err)
	}
	if len(live([]Ref{refOf(t, cmd.Process.Pid)})) != 1 {
		t.Fatal("process was ended")
	}
}
