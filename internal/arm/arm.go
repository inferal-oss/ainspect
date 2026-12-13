// Package arm reads the state of a local ARM (Agent Resource Manager,
// getarm.org) so ainspect's guardian can coordinate with ARM's host
// guardian instead of fighting it. It does not register with ARM, start its
// backend or talk to it: it reads ARM's configuration, its guardian journal
// and yield, and the process table. The one change it makes, only when the
// user asks, is taking over from ARM's guardian through ARM's own CLI
// (`arm guardian yield`), which ARM ends by itself when ainspect exits.
package arm

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// Guardian is what ainspect knows about ARM's host guardian.
type Guardian struct {
	Home    string
	Running bool   // ARM's backend (arm serve) is running for this home
	Mode    string // off, observe, advise or act
	Role    string // manned or unmanned
	// YieldedTo names the live process ARM's guardian has handed new steps
	// to, if any, and YieldPID is its PID.
	YieldedTo string
	YieldPID  int
}

// Acting reports whether ARM's guardian is live and may act on processes:
// its backend runs in act mode and it hasn't yielded to anyone.
func (g Guardian) Acting() bool { return g.Running && g.Mode == "act" && g.YieldPID == 0 }

// YieldedToUs reports whether ARM's guardian has yielded to this process.
func (g Guardian) YieldedToUs() bool { return g.YieldPID == os.Getpid() }

// Home returns ARM's state directory: $ARM_HOME, else the user
// configuration directory's "arm".
func Home() string {
	if h := os.Getenv("ARM_HOME"); h != "" {
		return h
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "arm")
}

// Read reports ARM's guardian configuration for home. running says whether
// its backend is up; the caller decides that from the process table (see
// IsBackend). A missing configuration means ARM isn't installed.
func Read(home string, running bool) (Guardian, bool) {
	g := Guardian{Home: home, Running: running, Mode: "off", Role: "manned"}
	f, err := os.Open(filepath.Join(home, "config.toml"))
	if err != nil {
		return g, false
	}
	defer f.Close()
	// The [guardian] table: enabled, mode, role. Enabling without a mode
	// selects act, as ARM does.
	enabled, mode := false, ""
	in := false
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = strings.TrimSpace(line[:i])
		}
		if strings.HasPrefix(line, "[") {
			in = line == "[guardian]"
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.Trim(strings.TrimSpace(v), `"'`)
		if !in {
			// Dotted keys outside the table: guardian.enabled = true.
			var found bool
			if k, found = strings.CutPrefix(k, "guardian."); !found {
				continue
			}
		}
		switch k {
		case "enabled":
			enabled = v == "true"
		case "mode":
			mode = v
		case "role":
			g.Role = v
		}
	}
	if enabled {
		g.Mode = mode
		if g.Mode == "" {
			g.Mode = "act"
		}
	}
	return g, true
}

// IsBackend recognises ARM's backend process for home: `arm --home HOME
// serve …` (or `arm serve` with the default home).
func IsBackend(exe string, args []string, home string) bool {
	if filepath.Base(exe) != "arm" {
		return false
	}
	serve, argHome := false, ""
	for i, a := range args {
		switch {
		case a == "serve":
			serve = true
		case a == "--home" && i+1 < len(args):
			argHome = args[i+1]
		case strings.HasPrefix(a, "--home="):
			argHome = strings.TrimPrefix(a, "--home=")
		}
	}
	if !serve {
		return false
	}
	return argHome == "" || filepath.Clean(argHome) == filepath.Clean(home)
}

// ActivePIDs returns the processes ARM's guardian is acting on right now:
// targets of reversible actions (deprioritize, freeze) not yet reverted,
// from its journal (<home>/guardian/actions.jsonl).
func ActivePIDs(home string) map[int]bool {
	f, err := os.Open(filepath.Join(home, "guardian", "actions.jsonl"))
	if err != nil {
		return nil
	}
	defer f.Close()
	type action struct {
		ID         string  `json:"id"`
		Outcome    string  `json:"outcome"`
		Reversible bool    `json:"reversible"`
		RevertedAt *string `json:"reverted_at"`
		Undoes     string  `json:"undoes"`
		Targets    []struct {
			PID int `json:"pid"`
		} `json:"targets"`
	}
	latest := map[string]action{}
	undone := map[string]bool{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 8<<20)
	for sc.Scan() {
		var rec struct {
			Action action `json:"action"`
		}
		if json.Unmarshal(sc.Bytes(), &rec) != nil || rec.Action.ID == "" {
			continue
		}
		latest[rec.Action.ID] = rec.Action
		if rec.Action.Undoes != "" && (rec.Action.Outcome == "applied" || rec.Action.Outcome == "partial") {
			undone[rec.Action.Undoes] = true
		}
	}
	out := map[int]bool{}
	for id, a := range latest {
		if !a.Reversible || a.RevertedAt != nil || undone[id] {
			continue
		}
		switch a.Outcome {
		case "applied", "partial", "pending":
			for _, t := range a.Targets {
				out[t.PID] = true
			}
		}
	}
	return out
}
