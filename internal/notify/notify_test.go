package notify

import (
	"strings"
	"testing"
)

func TestCommand(t *testing.T) {
	args, ok := command("linux", "ainspect", "pi · valet is waiting for input")
	if !ok || len(args) != 3 || args[0] != "notify-send" || args[2] != "pi · valet is waiting for input" {
		t.Errorf("linux: %q, %v", args, ok)
	}
	args, ok = command("darwin", "ainspect", "hi there")
	if !ok || args[0] != "osascript" || len(args) != 3 || !strings.Contains(args[2], "display notification") {
		t.Errorf("darwin: %q, %v", args, ok)
	}
	if _, ok := command("windows", "ainspect", "hi"); ok {
		t.Error("windows: expected no command")
	}
}
