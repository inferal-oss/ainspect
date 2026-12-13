package arm

import (
	"sync"
	"time"

	"github.com/inferal-oss/ainspect/internal/proc"
)

// Peer reports ARM's host guardian to ainspect's guardian. It refreshes at
// most every few seconds and never talks to ARM.
type Peer struct {
	home string

	mu      sync.Mutex
	at      time.Time
	g       Guardian
	found   bool
	claimed map[int]bool
}

// NewPeer watches the ARM installation at Home().
func NewPeer() *Peer { return &Peer{home: Home()} }

const refresh = 3 * time.Second

func (p *Peer) refresh() {
	if !p.at.IsZero() && time.Since(p.at) < refresh {
		return
	}
	p.at = time.Now()
	p.g, p.found = Read(p.home, false)
	p.claimed = nil
	if !p.found || p.g.Mode == "off" {
		return
	}
	p.g.Running = backendRunning(p.home)
	p.g.YieldedTo, p.g.YieldPID = readYield(p.home)
	if p.g.Running {
		p.claimed = ActivePIDs(p.home)
	}
}

// backendRunning looks for `arm … serve` for this home in the process table.
func backendRunning(home string) bool {
	infos, err := proc.List()
	if err != nil {
		return false
	}
	for _, in := range infos {
		if in.Name != "arm" {
			continue
		}
		if d, err := proc.LoadDetails(in.PID); err == nil && IsBackend(d.Exe, d.Args, home) {
			return true
		}
	}
	return false
}

// Status returns ARM's guardian state, and whether ARM is installed.
func (p *Peer) Status() (Guardian, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.refresh()
	return p.g, p.found
}

// State implements guardian.Peer: ARM's guardian counts as acting only
// when its backend is running in act mode.
func (p *Peer) State() (string, bool) {
	g, found := p.Status()
	if !found {
		return "", false
	}
	return "ARM's guardian", g.Acting()
}

// Claimed implements guardian.Peer: the PIDs ARM's guardian is acting on.
func (p *Peer) Claimed() map[int]bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.refresh()
	return p.claimed
}
