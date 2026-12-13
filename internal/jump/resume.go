package jump

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"github.com/inferal-oss/ainspect/internal/monitor"
)

// Resume reopens an ended chat in a new tab of the terminal ainspect runs
// in, typing the harness's resume command into a shell in the chat's
// directory, so the shell stays when the agent exits.
func Resume(ctx context.Context, g *monitor.Group) (string, error) {
	if len(g.Resume) == 0 {
		return "", errors.New("this agent can't reopen an ended chat")
	}
	dir := g.CWD
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		dir, _ = os.UserHomeDir()
	}
	cmd := shellJoin(g.Resume)
	manual := fmt.Errorf("can't open a tab in this terminal; to resume, run: cd %s && %s", shellQuote(dir), cmd)
	if isDry(ctx) {
		return fmt.Sprintf("would open a new tab in %s running %s", dir, cmd), nil
	}
	for _, a := range ancestors(os.Getpid()) {
		switch {
		case strings.HasPrefix(a.name, "tmux"):
			return resumeTmux(ctx, dir, cmd)
		case strings.HasSuffix(a.bundle, "/Ghostty.app"):
			return resumeAppleScript(ctx, "Ghostty", ghosttyNewTab, dir, cmd)
		case strings.HasSuffix(a.bundle, "/Terminal.app"):
			return resumeAppleScript(ctx, "Terminal", terminalNewTab, dir, cmd)
		case strings.HasSuffix(a.bundle, "/iTerm.app"):
			return resumeAppleScript(ctx, "iTerm2", itermNewTab, dir, cmd)
		case strings.HasSuffix(a.bundle, "/WezTerm.app"), runtime.GOOS == "linux" && strings.HasPrefix(a.name, "wezterm"):
			return resumeWezTerm(ctx, dir, cmd)
		}
	}
	return "", manual
}

func resumeTmux(ctx context.Context, dir, cmd string) (string, error) {
	out, err := exec.CommandContext(ctx, "tmux", "new-window", "-c", dir, "-P", "-F", "#{pane_id}").Output()
	if err != nil {
		return "", fmt.Errorf("tmux new-window: %w", err)
	}
	pane := strings.TrimSpace(string(out))
	if err := run(ctx, "tmux", "send-keys", "-t", pane, "-l", cmd); err != nil {
		return "", err
	}
	if err := run(ctx, "tmux", "send-keys", "-t", pane, "Enter"); err != nil {
		return "", err
	}
	return "opened tmux window " + pane + ": " + cmd, nil
}

func resumeWezTerm(ctx context.Context, dir, cmd string) (string, error) {
	out, err := exec.CommandContext(ctx, "wezterm", "cli", "spawn", "--cwd", dir).Output()
	if err != nil {
		return "", fmt.Errorf("wezterm cli spawn: %w", err)
	}
	pane := strings.TrimSpace(string(out))
	if err := run(ctx, "wezterm", "cli", "send-text", "--pane-id", pane, "--no-paste", cmd+"\n"); err != nil {
		return "", err
	}
	return "opened WezTerm pane " + pane + ": " + cmd, nil
}

func resumeAppleScript(ctx context.Context, app, script, dir, cmd string) (string, error) {
	out, err := exec.CommandContext(ctx, "osascript", "-e", script, dir, cmd).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%s: %v: %s", app, err, strings.TrimSpace(string(out)))
	}
	return fmt.Sprintf("opened a %s tab: %s", app, cmd), nil
}

const ghosttyNewTab = `on run argv
	tell application "Ghostty"
		set cfg to {initial working directory:item 1 of argv, initial input:(item 2 of argv) & linefeed}
		if (count of windows) > 0 then
			new tab in front window with configuration cfg
		else
			new window with configuration cfg
		end if
		activate
	end tell
end run`

// Terminal.app has no scriptable "new tab"; do script opens a window.
const terminalNewTab = `on run argv
	tell application "Terminal"
		do script "cd " & quoted form of (item 1 of argv) & " && " & (item 2 of argv)
		activate
	end tell
end run`

const itermNewTab = `on run argv
	tell application "iTerm2"
		if (count of windows) > 0 then
			tell current window to set t to (create tab with default profile)
			set s to current session of t
		else
			set s to current session of (create window with default profile)
		end if
		tell s to write text "cd " & quoted form of (item 1 of argv) & " && " & (item 2 of argv)
		activate
	end tell
end run`

// shellJoin quotes each argument for a POSIX shell where needed.
func shellJoin(args []string) string {
	out := make([]string, len(args))
	for i, a := range args {
		out[i] = shellQuote(a)
	}
	return strings.Join(out, " ")
}

func shellQuote(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./:=@+,", r))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
