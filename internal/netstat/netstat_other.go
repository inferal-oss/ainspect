//go:build !darwin

package netstat

import (
	"context"
	"errors"
)

// Per-process byte accounting on Linux needs eBPF or netlink sock_diag with
// extended info; until that lands we report the feature as unavailable.
const available = false

func Read(context.Context) (map[int]Counters, error) {
	return nil, errors.New("per-process network accounting is not supported on this platform yet")
}
