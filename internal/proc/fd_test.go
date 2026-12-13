package proc

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

// TestStdioTargets starts a child with stdout to a file and stderr to a
// pipe we hold, then checks FDs classifies both and finds the pipe's peer.
func TestStdioTargets(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "out.log")
	out, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	cmd := exec.Command("sleep", "5")
	cmd.Stdout = out
	pr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	_ = pr

	fds, err := FDs(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	byNum := map[int]FD{}
	for _, fd := range fds {
		byNum[fd.Num] = fd
	}
	resolved, _ := filepath.EvalSymlinks(logPath)
	if fd := byNum[1]; fd.Type != FDFile || !fd.Write || (fd.Path != logPath && fd.Path != resolved) {
		t.Fatalf("stdout = %+v, want writable file %s", fd, logPath)
	}
	if fd := byNum[2]; fd.Type != FDPipe || !fd.Write {
		t.Fatalf("stderr = %+v, want writable pipe", fd)
	}
	mine, err := FDs(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, fd := range mine {
		if PipePeer(byNum[2], fd) {
			found = true
		}
	}
	if !found {
		t.Fatal("did not find our end of the child's stderr pipe")
	}
}

// TestListenPorts listens on a port and finds it among our own sockets.
func TestListenPorts(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	port := l.Addr().(*net.TCPAddr).Port
	if got := ListenPorts(os.Getpid()); !slices.Contains(got, port) {
		t.Fatalf("listening on %d, found %v", port, got)
	}
}
