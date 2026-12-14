// Package format renders numbers for humans.
package format

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Bytes renders a byte count with a binary unit, e.g. "1.5G".
func Bytes(n float64) string {
	const unit = 1024
	units := []string{"B", "K", "M", "G", "T", "P"}
	i := 0
	for n >= unit && i < len(units)-1 {
		n /= unit
		i++
	}
	switch {
	case i == 0:
		return fmt.Sprintf("%.0f%s", n, units[i])
	case n < 10:
		return fmt.Sprintf("%.1f%s", n, units[i])
	default:
		return fmt.Sprintf("%.0f%s", n, units[i])
	}
}

// Rate renders bytes per second, or "-" when idle.
func Rate(n float64) string {
	if n < 1 {
		return "-"
	}
	return Bytes(n) + "/s"
}

// RatePair renders a read/write or in/out pair of rates compactly, e.g.
// "1.2M/-".
func RatePair(a, b float64) string {
	return compactRate(a) + "/" + compactRate(b)
}

func compactRate(r float64) string {
	if r < 1 {
		return "-"
	}
	return Bytes(r)
}

// Ago renders a coarse "time since" string.
func Ago(t time.Time, now time.Time) string {
	if t.IsZero() {
		return "-"
	}
	d := now.Sub(t)
	switch {
	case d < 0:
		return "now"
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

// Count renders large integers compactly, e.g. "12.3M".
func Count(n int64) string {
	switch {
	case n <= 0:
		return "-"
	case n < 1000:
		return fmt.Sprint(n)
	case n < 1_000_000:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	case n < 1_000_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	default:
		return fmt.Sprintf("%.1fB", float64(n)/1e9)
	}
}

// Path shortens the home directory to "~".
func Path(p string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	if p == home || strings.HasPrefix(p, strings.TrimSuffix(home, "/")+"/") {
		return "~" + p[len(home):]
	}
	return p
}

// Command flattens a command line onto one line and shortens long absolute
// paths in it ("/Users/me/.rustup/toolchains/x/bin/rustc" → "…/bin/rustc"),
// including those embedded in "--flag=/path" arguments.
func Command(cmd string) string {
	fields := strings.Fields(cmd)
	for i, f := range fields {
		prefix, path := "", f
		if k, v, ok := strings.Cut(f, "="); ok && strings.HasPrefix(v, "/") {
			prefix, path = k+"=", v
		}
		fields[i] = prefix + shortPath(path)
	}
	return strings.Join(fields, " ")
}

func shortPath(p string) string {
	if !strings.HasPrefix(p, "/") || len(p) <= 32 {
		return p
	}
	p = Path(p)
	if len(p) <= 32 {
		return p
	}
	parts := strings.Split(strings.TrimSuffix(p, "/"), "/")
	if len(parts) <= 3 {
		return p
	}
	return "…/" + strings.Join(parts[len(parts)-2:], "/")
}

// Ports renders listening ports as ":3000 :5173", or "" for none.
func Ports(ports []int) string {
	out := make([]string, len(ports))
	for i, p := range ports {
		out[i] = ":" + strconv.Itoa(p)
	}
	return strings.Join(out, " ")
}

// Pct renders a percentage with the precision its size deserves: "62%",
// "4.2%", "0.35%".
func Pct(p float64) string {
	switch {
	case p >= 10 || p == 0:
		return fmt.Sprintf("%.0f%%", p)
	case p >= 1:
		return fmt.Sprintf("%.1f%%", p)
	case p >= 0.01:
		return fmt.Sprintf("%.2f%%", p)
	}
	return "<0.01%"
}

// Until renders the time left until t coarsely: "40m", "16h", "3d".
func Until(t, now time.Time) string { return Ago(now, t) }
