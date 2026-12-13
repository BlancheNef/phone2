package resource

import (
	"testing"
)

func TestWindowUsesDeltasAndActualDuration(t *testing.T) {
	var s Sampler
	a := "pgscan_direct 101\nworkingset_refault_file 1000\n"
	b := "pgscan_direct 104\nworkingset_refault_file 1000\n"
	if s.observe(1000, a) != nil {
		t.Fatal("a single snapshot has no window")
	}
	if w := s.observe(4000, b); w == nil || *w != (Window{3000, 3, 0}) {
		t.Fatal(w)
	}
	if w := s.observe(12000, b); w == nil || *w != (Window{8000, 0, 0}) {
		t.Fatal(w)
	}
	if s.observe(30000, b) != nil || s.observe(31000, a) != nil {
		t.Fatal("gap or counter reset")
	}
	for _, bad := range []string{"pgscan_direct 0\n", "pgscan_direct invalid\nworkingset_refault_file 3\n"} {
		if s.observe(32000, bad) != nil || s.observe(33000, a) != nil {
			t.Fatal("unavailable fabricated a delta")
		}
	}
}

func TestMemorySnapshot(t *testing.T) {
	m, err := ParseMemory("MemTotal: 11712616 kB\nMemFree: 12 kB\nMemAvailable: 1805312 kB\n")
	if err != nil || m != (Memory{TotalMiB: 11438, AvailableMiB: 1763, AvailablePct: 15.4}) {
		t.Fatalf("snapshot %+v, err=%v", m, err)
	}
	if _, err := ParseMemory("MemAvailable: 1805312 kB\n"); err == nil {
		t.Fatal("missing MemTotal accepted")
	}
}
