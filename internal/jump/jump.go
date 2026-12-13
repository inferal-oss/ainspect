// Package jump brings an agent chat to the foreground: the terminal tab it
// runs in, or the desktop app showing it.
package jump

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"runtime"
	"strings"

	"github.com/inferal-oss/ainspect/internal/monitor"
	"github.com/inferal-oss/ainspect/internal/proc"
)

type dryRunKey struct{}

// DryRun returns a context under which Go only describes what it would do.
func DryRun(ctx context.Context) context.Context {
	return context.WithValue(ctx, dryRunKey{}, true)
}

func isDry(ctx context.Context) bool { return ctx.Value(dryRunKey{}) != nil }

// Go focuses the chat represented by g and describes what it did.
func Go(ctx context.Context, g *monitor.Group) (string, error) {
	if g.Desktop || g.Kind == monitor.KindApp {
		if link := deepLink(g); link != "" {
			return "opened " + link, openURL(ctx, link)
		}
	}
	if g.TTY != "" && g.RootPID != 0 {
		return focusTTY(ctx, g.TTY, g.RootPID, 0)
	}
	if link := deepLink(g); link != "" {
		return "opened " + link, openURL(ctx, link)
	}
	return "", errors.New("don't know where this chat lives (no terminal and no desktop session)")
}

func deepLink(g *monitor.Group) string {
	switch {
	case g.Agent == "claude" && g.Kind == monitor.KindChat && g.HostSessionID != "":
		return "claude://code/continue?session=" + url.QueryEscape(g.HostSessionID)
	case g.Agent == "codex" && g.Kind == monitor.KindChat:
		return "codex://threads/" + url.PathEscape(g.ID)
	case g.Kind == monitor.KindHost && g.TTY == "" && g.Agent == "codex":
		return "codex://"
	case g.Kind == monitor.KindApp && g.Agent == "claude":
		return "claude://"
	case g.Kind == monitor.KindApp && g.Agent == "codex":
		return "codex://"
	}
	return ""
}

func openURL(ctx context.Context, u string) error {
	opener := "xdg-open"
	if runtime.GOOS == "darwin" {
		opener = "open"
	}
	return run(ctx, opener, u)
}

// focusTTY finds the terminal emulator (or multiplexer) that owns tty by
// walking up from pid, then asks it to focus that tty.
func focusTTY(ctx context.Context, tty string, pid int, depth int) (string, error) {
	if depth > 3 {
		return "", errors.New("terminal nesting too deep")
	}
	for _, a := range ancestors(pid) {
		name := a.name
		switch {
		case strings.HasPrefix(name, "tmux"):
			return focusTmux(ctx, tty, depth)
		case name == "zellij":
			return "", fmt.Errorf("zellij is not supported yet (session on %s)", tty)
		}
		if a.bundle == "" {
			continue
		}
		switch {
		case strings.HasSuffix(a.bundle, "/Ghostty.app"):
			return focusAppleScript(ctx, "Ghostty", ghosttyScript, tty)
		case strings.HasSuffix(a.bundle, "/Terminal.app"):
			return focusAppleScript(ctx, "Terminal", terminalScript, tty)
		case strings.HasSuffix(a.bundle, "/iTerm.app"):
			return focusAppleScript(ctx, "iTerm2", itermScript, tty)
		case strings.HasSuffix(a.bundle, "/WezTerm.app"):
			return focusWezTerm(ctx, tty, a.bundle)
		default:
			// Unknown emulator: we can at least raise it.
			if err := run(ctx, "open", "-a", a.bundle); err != nil {
				return "", err
			}
			return fmt.Sprintf("activated %s (can't select tabs there; look for %s)", a.bundle, tty), nil
		}
	}
	return "", fmt.Errorf("no terminal emulator found above pid %d (%s)", pid, tty)
}

type ancestor struct {
	pid    int
	name   string
	bundle string // macOS .app bundle path, if the process lives in one
}

func ancestors(pid int) []ancestor {
	infos, err := proc.List()
	if err != nil {
		return nil
	}
	byPID := make(map[int]proc.Info, len(infos))
	for _, in := range infos {
		byPID[in.PID] = in
	}
	var out []ancestor
	for seen := 0; pid > 1 && seen < 64; seen++ {
		in, ok := byPID[pid]
		if !ok {
			break
		}
		a := ancestor{pid: pid, name: in.Name}
		if d, _ := proc.LoadDetails(pid); d != nil && d.Exe != "" {
			if i := strings.Index(d.Exe, ".app/Contents/MacOS/"); i >= 0 {
				a.bundle = d.Exe[:i+len(".app")]
			}
		}
		out = append(out, a)
		pid = in.PPID
	}
	return out
}

const ghosttyScript = `on run argv
	set target to item 1 of argv
	tell application "Ghostty"
		repeat with t in terminals
			if tty of t is target then
				focus t
				activate
				return "ok"
			end if
		end repeat
	end tell
	return "missing"
end run`

const terminalScript = `on run argv
	set target to item 1 of argv
	tell application "Terminal"
		repeat with w in windows
			repeat with t in tabs of w
				if tty of t is target then
					set selected of t to true
					set index of w to 1
					activate
					return "ok"
				end if
			end repeat
		end repeat
	end tell
	return "missing"
end run`

const itermScript = `on run argv
	set target to item 1 of argv
	tell application "iTerm2"
		repeat with w in windows
			repeat with t in tabs of w
				repeat with s in sessions of t
					if tty of s is target then
						select w
						select t
						select s
						activate
						return "ok"
					end if
				end repeat
			end repeat
		end repeat
	end tell
	return "missing"
end run`

func focusAppleScript(ctx context.Context, app, script, tty string) (string, error) {
	if isDry(ctx) {
		return fmt.Sprintf("would focus the %s tab on %s", app, tty), nil
	}
	out, err := exec.CommandContext(ctx, "osascript", "-e", script, tty).CombinedOutput()
	res := strings.TrimSpace(string(out))
	if err != nil {
		return "", fmt.Errorf("%s: %v: %s", app, err, res)
	}
	if res != "ok" {
		return "", fmt.Errorf("%s has no tab on %s", app, tty)
	}
	return fmt.Sprintf("focused %s tab on %s", app, tty), nil
}

func focusWezTerm(ctx context.Context, tty, bundle string) (string, error) {
	out, err := exec.CommandContext(ctx, "wezterm", "cli", "list", "--format", "json").Output()
	if err != nil {
		return "", fmt.Errorf("wezterm cli list: %w", err)
	}
	paneID, err := weztermPane(out, tty)
	if err != nil {
		return "", err
	}
	if err := run(ctx, "wezterm", "cli", "activate-pane", "--pane-id", paneID); err != nil {
		return "", err
	}
	_ = run(ctx, "open", "-a", bundle)
	return fmt.Sprintf("focused WezTerm pane %s on %s", paneID, tty), nil
}

// focusTmux selects the pane on tty, switching an attached client to it when
// necessary, then focuses the terminal showing that client.
func focusTmux(ctx context.Context, tty string, depth int) (string, error) {
	out, err := exec.CommandContext(ctx, "tmux", "list-panes", "-a", "-F", "#{pane_tty}\t#{pane_id}\t#{session_name}").Output()
	if err != nil {
		return "", fmt.Errorf("tmux list-panes: %w", err)
	}
	var pane, session string
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Split(line, "\t")
		if len(f) == 3 && f[0] == tty {
			pane, session = f[1], f[2]
			break
		}
	}
	if pane == "" {
		return "", fmt.Errorf("no tmux pane on %s", tty)
	}
	if err := run(ctx, "tmux", "select-window", "-t", pane); err != nil {
		return "", err
	}
	if err := run(ctx, "tmux", "select-pane", "-t", pane); err != nil {
		return "", err
	}
	out, err = exec.CommandContext(ctx, "tmux", "list-clients", "-F", "#{client_tty}\t#{client_pid}\t#{session_name}").Output()
	if err != nil {
		return "", fmt.Errorf("tmux list-clients: %w", err)
	}
	var clientTTY, clientPID, fallbackTTY, fallbackPID string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 3 {
			continue
		}
		if f[2] == session {
			clientTTY, clientPID = f[0], f[1]
			break
		}
		if fallbackTTY == "" {
			fallbackTTY, fallbackPID = f[0], f[1]
		}
	}
	if clientTTY == "" {
		if fallbackTTY == "" {
			return fmt.Sprintf("selected tmux pane %s (no client attached)", pane), nil
		}
		if err := run(ctx, "tmux", "switch-client", "-c", fallbackTTY, "-t", pane); err != nil {
			return "", err
		}
		clientTTY, clientPID = fallbackTTY, fallbackPID
	}
	var cpid int
	fmt.Sscan(clientPID, &cpid)
	msg, err := focusTTY(ctx, clientTTY, cpid, depth+1)
	if err != nil {
		return fmt.Sprintf("selected tmux pane %s", pane), err
	}
	return fmt.Sprintf("selected tmux pane %s; %s", pane, msg), nil
}

func run(ctx context.Context, name string, args ...string) error {
	if isDry(ctx) {
		fmt.Printf("would run: %s %s\n", name, strings.Join(args, " "))
		return nil
	}
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %v: %s", name, err, strings.TrimSpace(string(out)))
	}
	return nil
}
