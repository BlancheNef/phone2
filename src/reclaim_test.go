package main

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"
)

func TestWindowUsesDeltasAndActualDuration(t *testing.T) {
	var s reclaimSampler
	a := "pgscan_direct 101\nworkingset_refault_file 1000\n"
	b := "pgscan_direct 104\nworkingset_refault_file 1000\n"
	if s.observe(1000, a) != nil {
		t.Fatal("a single snapshot has no window")
	}
	if w := s.observe(4000, b); w == nil || *w != (reclaimWindow{3000, 3, 0}) {
		t.Fatal(w)
	}
	if w := s.observe(12000, b); w == nil || *w != (reclaimWindow{8000, 0, 0}) {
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

// Explicit on-device smoke check. No HTTP request and no app interaction.
func TestPhoneReclaimPayload(t *testing.T) {
	if os.Getenv("PHONE2_TEST_DEVICE") != "1" {
		t.Skip("requires the experiment phone")
	}
	var s reclaimSampler
	s.sample()
	time.Sleep(time.Second)
	r := predictionRequest{}
	r.Memory.Reclaim = s.sample()
	if r.Memory.Reclaim == nil {
		t.Fatal("missing vmstat evidence")
	}
	b, err := buildPrediction(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	var result struct{ Memory memorySnapshot }
	if err = json.Unmarshal(b, &result); err != nil || result.Memory.Reclaim == nil || *result.Memory.Reclaim != *r.Memory.Reclaim {
		t.Fatalf("serialized window mismatch: %v", err)
	}
	t.Logf("reclaim window: %+v", *result.Memory.Reclaim)
}
