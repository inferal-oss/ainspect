package control

import (
	"slices"
	"testing"
)

func TestCPUList(t *testing.T) {
	got, err := ParseCPUList(" 6, 0-3 ,2")
	if err != nil || !slices.Equal(got, []int{0, 1, 2, 3, 6}) {
		t.Fatalf("parse: %v %v", got, err)
	}
	if s := FormatCPUList(got); s != "0-3,6" {
		t.Fatalf("format: %q", s)
	}
	for _, bad := range []string{"", "x", "3-1", "-1"} {
		if _, err := ParseCPUList(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
}
