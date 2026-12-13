package guardian

import (
	"context"
	"os/exec"
	"runtime"
	"time"

	"github.com/inferal-oss/ainspect/internal/control"
	"github.com/inferal-oss/ainspect/internal/proc"
)

// System is the real Actuator: signals, scheduling policy and desktop
// notifications.
type System struct{}

func (System) Pause(procs []ProcRef) (int, error)  { return control.Pause(revalidate(procs)) }
func (System) Resume(procs []ProcRef) (int, error) { return control.Resume(revalidate(procs)) }
func (System) Deprioritize(procs []ProcRef) ([]control.Prior, error) {
	return control.Deprioritize(revalidate(procs))
}
func (System) Restore(priors []control.Prior) error { return control.Restore(priors) }
func (System) Protected() map[int]bool              { return control.ProtectedPIDs() }
func (System) Alive(r ProcRef) bool                 { return Alive()(r) }

// revalidate keeps only processes that are still the same instance (PID
// and start time) right before acting, so a PID reused since the snapshot
// is never signalled. macOS has no process descriptors to close the
// remaining window entirely.
func revalidate(procs []ProcRef) []int {
	alive := Alive()
	out := make([]int, 0, len(procs))
	for _, r := range procs {
		if alive(r) {
			out = append(out, r.PID)
		}
	}
	return out
}

// Notify posts a desktop notification without blocking the caller.
func (System) Notify(title, body string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		switch runtime.GOOS {
		case "darwin":
			script := `on run argv
	display notification (item 2 of argv) with title (item 1 of argv) sound name "Basso"
end run`
			_ = exec.CommandContext(ctx, "osascript", "-e", script, title, body).Run()
		default:
			if path, err := exec.LookPath("notify-send"); err == nil {
				_ = exec.CommandContext(ctx, path, "-u", "critical", title, body).Run()
			}
		}
	}()
}

// Alive reports whether the process instance still exists.
func Alive() func(ProcRef) bool {
	infos, err := proc.List()
	live := map[ProcRef]bool{}
	if err == nil {
		for _, in := range infos {
			live[ProcRef{PID: in.PID, Start: in.Start.UnixMicro()}] = true
		}
	}
	return func(r ProcRef) bool { return live[r] }
}
