// Package notify sends best-effort desktop notifications. Notification is
// a courtesy: Desktop never reports failure and never blocks — a missing
// notify-send, a busy desktop, an unsupported platform all pass silently.
package notify

import (
	"fmt"
	"os/exec"
	"runtime"
)

// Desktop shows a desktop notification, if the platform has a way to.
func Desktop(title, body string) {
	args, ok := command(runtime.GOOS, title, body)
	if !ok {
		return
	}
	_ = exec.Command(args[0], args[1:]...).Start()
}

// command builds the notification command for a platform, if it has one.
func command(goos, title, body string) ([]string, bool) {
	switch goos {
	case "linux":
		return []string{"notify-send", title, body}, true
	case "darwin":
		script := fmt.Sprintf("display notification %q with title %q", body, title)
		return []string{"osascript", "-e", script}, true
	}
	return nil, false
}
