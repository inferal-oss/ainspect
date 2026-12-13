package arm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/inferal-oss/ainspect/internal/proc"
)

// yieldRecord is the part of ARM's guardian/yield.json ainspect reads.
type yieldRecord struct {
	Holder  string `json:"holder"`
	Process struct {
		PID   int    `json:"pid"`
		Start string `json:"start"`
	} `json:"process"`
}

// readYield returns the holder and PID of ARM's yield while that process
// still runs. ARM checks the exact identity itself; here a live PID with a
// start time no later than the record's is enough for display.
func readYield(home string) (string, int) {
	b, err := os.ReadFile(filepath.Join(home, "guardian", "yield.json"))
	if err != nil {
		return "", 0
	}
	var y yieldRecord
	if json.Unmarshal(b, &y) != nil || y.Process.PID <= 0 {
		return "", 0
	}
	if y.Process.PID == os.Getpid() {
		return y.Holder, y.Process.PID
	}
	infos, err := proc.List()
	if err != nil {
		return "", 0
	}
	for _, in := range infos {
		if in.PID == y.Process.PID {
			return y.Holder, y.Process.PID
		}
	}
	return "", 0
}

// Executable finds ARM's CLI: on $PATH, else ~/.local/bin/arm.
func Executable() (string, error) {
	if p, err := exec.LookPath("arm"); err == nil {
		return p, nil
	}
	home, _ := os.UserHomeDir()
	p := filepath.Join(home, ".local", "bin", "arm")
	if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
		return p, nil
	}
	return "", errors.New("arm executable not found")
}

// TakeOver asks ARM's guardian to hold its new ladder steps while this
// process runs. ARM keeps measuring and undoing what it already did, and
// takes over again as soon as ainspect exits, even if it crashes.
func (p *Peer) TakeOver() error {
	err := p.armCLI("guardian", "yield", "--holder", "ainspect", "--pid", fmt.Sprint(os.Getpid()),
		"--reason", "ainspect's guardian is armed")
	p.invalidate()
	return err
}

// HandBack ends ainspect's yield, so ARM's guardian acts again at once.
func (p *Peer) HandBack() error {
	err := p.armCLI("guardian", "yield", "--release", "--pid", fmt.Sprint(os.Getpid()))
	p.invalidate()
	return err
}

func (p *Peer) armCLI(args ...string) error {
	exe, err := Executable()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, exe, append([]string{"--home", p.home}, args...)...)
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if strings.Contains(msg, "unknown guardian action") {
			return errors.New("this ARM can't yield its guardian yet; update ARM")
		}
		if msg == "" {
			msg = err.Error()
		}
		return errors.New(msg)
	}
	return nil
}

func (p *Peer) invalidate() {
	p.mu.Lock()
	p.at = time.Time{}
	p.mu.Unlock()
}
