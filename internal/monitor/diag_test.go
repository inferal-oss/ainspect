package monitor

import (
	"context"
	"os"
	"sort"
	"testing"
	"time"

	"github.com/inferal-oss/ainspect/internal/proc"
)

// TestDiagUnattributed lists busy processes of this user that no chat
// claims, with ancestry, to investigate missing chats. Developer-only.
func TestDiagUnattributed(t *testing.T) {
	if os.Getenv("AINSPECT_DIAG") == "" {
		t.Skip()
	}
	s := NewSampler()
	ctx := context.Background()
	s.Sample(ctx)
	time.Sleep(1500 * time.Millisecond)
	snap, _ := s.Sample(ctx)
	owned := map[int]string{}
	for _, g := range snap.Groups {
		for _, p := range g.Procs {
			owned[p.PID] = g.Key + " " + g.Title
		}
	}
	infos, _ := proc.List()
	byPID := map[int]proc.Info{}
	for _, in := range infos {
		byPID[in.PID] = in
	}
	type row struct {
		pid int
		cpu float64
	}
	var rows []row
	for _, in := range infos {
		if in.UID != os.Getuid() || owned[in.PID] != "" {
			continue
		}
		u1, err := proc.ReadUsage(in.PID)
		if err != nil {
			continue
		}
		time.Sleep(0)
		_ = u1
		rows = append(rows, row{in.PID, 0})
	}
	// CPU over a short window for the unowned ones.
	first := map[int]time.Duration{}
	for _, r := range rows {
		u, _ := proc.ReadUsage(r.pid)
		first[r.pid] = u.CPU
	}
	time.Sleep(time.Second)
	for i := range rows {
		u, _ := proc.ReadUsage(rows[i].pid)
		rows[i].cpu = 100 * (u.CPU - first[rows[i].pid]).Seconds()
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].cpu > rows[j].cpu })
	for _, r := range rows[:min(15, len(rows))] {
		if r.cpu < 1 {
			break
		}
		d, err := proc.LoadDetails(r.pid)
		t.Logf("UNOWNED pid=%d cpu=%.0f%% name=%s err=%v env=%v", r.pid, r.cpu, byPID[r.pid].Name, err, d.Env)
		t.Logf("   cmd: %.160s", d.Command(""))
		for p, depth := byPID[r.pid].PPID, 0; p > 1 && depth < 8; depth++ {
			pd, _ := proc.LoadDetails(p)
			t.Logf("   ↑ %d %s owner=%q env=%v :: %.100s", p, byPID[p].Name, owned[p], pd.Env, pd.Command(""))
			p = byPID[p].PPID
		}
	}
}
