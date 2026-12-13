package monitor

import "github.com/inferal-oss/ainspect/internal/proc"

// Sched are scheduling rates over the last interval.
type Sched struct {
	// WaitPct is time spent runnable but waiting for a core, in percent of
	// one core: a busy process with a high WaitPct is starved by contention.
	WaitPct float64
	// IPC is instructions retired per cycle; low values point at stalls on
	// memory (cache misses). Zero when unavailable.
	IPC float64
	// PCorePct is the share of CPU time spent on performance cores (Apple
	// silicon), 0..100. Negative when unavailable.
	PCorePct   float64
	CSwRate    float64 // context switches per second
	InvolRate  float64 // involuntary context switches (preemptions) per second
	PageInRate float64 // major faults (pages read from disk) per second

	// Raw deltas, for weighting group averages.
	instr, cycles float64
	cpu, pcore    float64
	hasPCore      bool
}

func schedRates(prev, cur proc.Usage, dt float64) Sched {
	s := Sched{PCorePct: -1}
	s.WaitPct = 100 * (cur.RunWait - prev.RunWait).Seconds() / dt
	s.CSwRate = rate(prev.CtxSwitches, cur.CtxSwitches, dt)
	s.InvolRate = rate(prev.Involuntary, cur.Involuntary, dt)
	s.PageInRate = rate(prev.PageIns, cur.PageIns, dt)
	if cur.Cycles > prev.Cycles {
		s.instr = float64(cur.Instructions - prev.Instructions)
		s.cycles = float64(cur.Cycles - prev.Cycles)
		s.IPC = s.instr / s.cycles
	}
	s.cpu = (cur.CPU - prev.CPU).Seconds()
	if cur.PCoreCPU > 0 || prev.PCoreCPU > 0 {
		s.pcore = (cur.PCoreCPU - prev.PCoreCPU).Seconds()
		s.hasPCore = true
		if s.cpu > 0 {
			s.PCorePct = min(100*s.pcore/s.cpu, 100)
		}
	}
	s.WaitPct = max(s.WaitPct, 0)
	return s
}

// add folds a process's rates into a group total; averages are weighted
// by cycles (IPC) and CPU time (P-core share).
func (s *Sched) add(o Sched) {
	s.WaitPct += o.WaitPct
	s.CSwRate += o.CSwRate
	s.InvolRate += o.InvolRate
	s.PageInRate += o.PageInRate
	s.instr += o.instr
	s.cycles += o.cycles
	s.cpu += o.cpu
	s.pcore += o.pcore
	if s.cycles > 0 {
		s.IPC = s.instr / s.cycles
	}
	s.hasPCore = s.hasPCore || o.hasPCore
	s.PCorePct = -1
	if s.hasPCore && s.cpu > 0 {
		s.PCorePct = min(100*s.pcore/s.cpu, 100)
	}
}

// Contended reports whether a process or group looks starved for CPU: it
// spends at least as long waiting for a core as a third of what it runs.
func (s Sched) Contended(cpuPct float64) bool {
	return s.WaitPct >= 10 && s.WaitPct >= cpuPct/3
}
