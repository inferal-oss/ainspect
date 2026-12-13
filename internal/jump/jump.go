// Package jump brings an agent chat to the foreground: the terminal tab it
// runs in, or the desktop app showing it.
package jump

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/inferal-oss/ainspect/internal/harness"
	"github.com/inferal-oss/ainspect/internal/monitor"
	"github.com/inferal-oss/ainspect/internal/proc"
)

type dryRunKey struct{}

// DryRun returns a context under which Go only describes what it would do.
func DryRun(ctx context.Context) context.Context {
	return context.WithValue(ctx, dryRunKey{}, true)
}

func isDry(ctx context.Context) bool { return ctx.Value(dryRunKey{}) != nil }

// Go focuses the chat represented by g and describes what it did: the
// harness's own way for desktop sessions, else the terminal tab it runs
// in, else the harness's way if it has one. An ended chat is reopened.
func Go(ctx context.Context, g *monitor.Group) (string, error) {
	if g.Ended && len(g.Resume) > 0 {
		return Resume(ctx, g)
	}
	if (g.Desktop || g.Kind == monitor.KindApp) && g.Goto != nil {
		return follow(ctx, g.Goto)
	}
	if g.TTY != "" && g.RootPID != 0 {
		return focusTTY(ctx, g.TTY, g.RootPID, titleHints(g), 0)
	}
	if g.Goto != nil {
		return follow(ctx, g.Goto)
	}
	return "", errors.New("don't know where this chat lives (no terminal and no desktop session)")
}

// follow opens a harness's Goto URL or runs its command.
func follow(ctx context.Context, gt *harness.Goto) (string, error) {
	switch {
	case gt.URL != "":
		return "opened " + gt.URL, openURL(ctx, gt.URL)
	case len(gt.Command) > 0:
		return "ran " + strings.Join(gt.Command, " "), run(ctx, gt.Command[0], gt.Command[1:]...)
	}
	return "", errors.New("the harness gave no way to go to this session")
}

func openURL(ctx context.Context, u string) error {
	opener := "xdg-open"
	if runtime.GOOS == "darwin" {
		opener = "open"
	}
	return run(ctx, opener, u)
}

// titleHints are the window titles a chat's terminal is expected to carry,
// strongest first: the Pi-family agents title their window "π - <dir>", and
// other agents often title it after the working directory too.
func titleHints(g *monitor.Group) []string {
	if g.CWD == "" {
		return nil
	}
	base := filepath.Base(g.CWD)
	if base == "" || base == "." || base == string(filepath.Separator) {
		return nil
	}
	var hints []string
	if g.Agent == "pi" || g.Agent == "omp" {
		hints = append(hints, "π - "+base)
	}
	return append(hints, base)
}

// focusTTY finds the terminal emulator (or multiplexer) that owns tty by
// walking up from pid, then asks it to focus that tty.
func focusTTY(ctx context.Context, tty string, pid int, hints []string, depth int) (string, error) {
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
			if runtime.GOOS == "linux" && linuxEmulators[name] {
				return focusWayland(ctx, tty, a.pid, hints)
			}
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
	msg, err := focusTTY(ctx, clientTTY, cpid, nil, depth+1)
	if err != nil {
		return fmt.Sprintf("selected tmux pane %s", pane), err
	}
	return fmt.Sprintf("selected tmux pane %s; %s", pane, msg), nil
}

// linuxEmulators are terminal emulators ainspect can raise on Linux. The
// focus itself happens at the compositor (Hyprland), so every emulator is
// handled the same way; names are process names as they appear in the
// ancestor chain (comm, truncated to 15 characters).
var linuxEmulators = map[string]bool{
	"alacritty":       true,
	"foot":            true,
	"footclient":      true,
	"ghostty":         true,
	"gnome-terminal-": true, // comm of gnome-terminal-server
	"kitty":           true,
	"konsole":         true,
	"lxterminal":      true,
	"mate-terminal":   true,
	"qterminal":       true,
	"terminator":      true,
	"tilix":           true,
	"urxvt":           true,
	"wezterm":         true,
	"wezterm-gui":     true,
	"xfce4-terminal":  true,
	"xterm":           true,
}

// hyprWindow is one entry of `hyprctl clients -j`.
type hyprWindow struct {
	Address string `json:"address"`
	PID     int    `json:"pid"`
	Title   string `json:"title"`
}

// focusWayland focuses a terminal emulator's window through Hyprland. One
// emulator process can host several windows (Ghostty runs single-instance),
// so the window whose title matches one of the chat's hints wins; a lone
// window needs no disambiguation.
func focusWayland(ctx context.Context, tty string, pid int, hints []string) (string, error) {
	if os.Getenv("HYPRLAND_INSTANCE_SIGNATURE") == "" {
		return "", fmt.Errorf("no Hyprland session to focus the terminal on %s", tty)
	}
	out, err := exec.CommandContext(ctx, "hyprctl", "clients", "-j").Output()
	if err != nil {
		return "", fmt.Errorf("hyprctl clients: %w", err)
	}
	var wins []hyprWindow
	if err := json.Unmarshal(out, &wins); err != nil {
		return "", fmt.Errorf("hyprctl clients: %w", err)
	}
	w := pickHyprWindow(wins, pid, hints)
	if w == nil {
		return "", fmt.Errorf("no window of the terminal on %s matches %v", tty, hints)
	}
	if err := focusWindow(ctx, w.Address); err != nil {
		return "", err
	}
	return fmt.Sprintf("focused %q on %s", w.Title, tty), nil
}

// focusWindow raises one Hyprland window. Current Hyprland (0.56 and
// newer) dispatches through its Lua API; older releases take the classic
// dispatcher string, so try both and keep the window-address error of the
// current form if neither works.
func focusWindow(ctx context.Context, address string) error {
	err := run(ctx, "hyprctl", "dispatch", "hl.dsp.focus({window='address:"+address+"'})")
	if err == nil {
		return nil
	}
	if legacy := run(ctx, "hyprctl", "dispatch", "focuswindow", "address:"+address); legacy == nil {
		return nil
	}
	return err
}

// pickHyprWindow chooses the window to focus among the ones the emulator
// process owns: an exact title match beats a substring match, which beats
// the process's only window.
func pickHyprWindow(wins []hyprWindow, pid int, hints []string) *hyprWindow {
	var own []hyprWindow
	for _, w := range wins {
		if w.PID == pid {
			own = append(own, w)
		}
	}
	if len(own) == 1 {
		return &own[0]
	}
	if len(own) == 0 {
		return nil
	}
	for _, hint := range hints {
		for i := range own {
			if own[i].Title == hint {
				return &own[i]
			}
		}
	}
	for _, hint := range hints {
		lh := strings.ToLower(hint)
		for i := range own {
			if strings.Contains(strings.ToLower(own[i].Title), lh) {
				return &own[i]
			}
		}
	}
	return nil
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
