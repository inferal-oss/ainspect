package monitor

import (
	"strings"

	"github.com/inferal-oss/ainspect/internal/format"
)

// Args returns the process's arguments, without the executable, flattened
// and with long paths shortened for display.
func (p *Proc) Args() string {
	args := p.Cmd
	switch {
	case p.Exe != "" && strings.HasPrefix(p.Cmd, p.Exe) &&
		(len(p.Cmd) == len(p.Exe) || p.Cmd[len(p.Exe)] == ' '):
		args = p.Cmd[len(p.Exe):]
	default:
		if f := strings.Fields(p.Cmd); len(f) > 0 {
			args = strings.TrimPrefix(p.Cmd, f[0])
		}
	}
	if args = format.Command(args); args != "" {
		return " " + args
	}
	return ""
}

// Idle reports whether the process did nothing measurable last interval.
func (p *Proc) Idle() bool {
	return p.CPUPct < 0.5 && p.DiskReadRate+p.DiskWriteRate+p.NetInRate+p.NetOutRate < 1
}
