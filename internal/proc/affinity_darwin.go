//go:build darwin

package proc

// Affinity is not observable on macOS (Apple silicon has no CPU affinity).
func Affinity(int) []int { return nil }
