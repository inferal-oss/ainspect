//go:build darwin

package netstat

import (
	"bufio"
	"bytes"
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const available = true

// Read takes one nettop sample: per-process cumulative bytes in/out, keyed
// by PID. nettop is part of the base system and needs no privileges for the
// caller's own processes.
func Read(ctx context.Context) (map[int]Counters, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/nettop",
		"-P", "-L", "1", "-x", "-n", "-J", "bytes_in,bytes_out").Output()
	if err != nil {
		return nil, err
	}
	res := make(map[int]Counters)
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		// "name.pid,bytes_in,bytes_out,"; the name may itself contain dots
		// or commas, so parse from the right.
		f := strings.Split(strings.TrimSuffix(sc.Text(), ","), ",")
		if len(f) < 3 {
			continue
		}
		id := strings.Join(f[:len(f)-2], ",")
		dot := strings.LastIndexByte(id, '.')
		if dot < 0 {
			continue
		}
		pid, err := strconv.Atoi(id[dot+1:])
		if err != nil {
			continue
		}
		in, err1 := strconv.ParseUint(f[len(f)-2], 10, 64)
		outb, err2 := strconv.ParseUint(f[len(f)-1], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		res[pid] = Counters{In: in, Out: outb}
	}
	return res, nil
}
