package main

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/BlancheNef/phone2/src/observe"
	"github.com/BlancheNef/phone2/src/predict"
	"github.com/BlancheNef/phone2/src/resource"
)

func TestPhoneVisibleStructure(t *testing.T) {
	if os.Getenv("PHONE2_TEST_DEVICE") != "1" {
		t.Skip("requires device")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var tree *observe.ControlNode
	var err error
	if path := os.Getenv("PHONE2_TEST_TREE_FILE"); path != "" {
		tree, err = observe.LoadControlTree(path)
	} else {
		var f observe.Foreground
		f, err = observe.CurrentForeground(ctx)
		if err == nil {
			tree, err = observe.ReadControlTree(ctx, f.WindowID)
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	s := observe.DescribePage(tree).Structure
	total := 0
	for _, n := range s.Types {
		total += n
	}
	if s.Nodes == 0 || total != s.Nodes {
		t.Fatal("inconsistent counts")
	}
	t.Logf("visible nodes=%d clickable=%d scrollable=%d", s.Nodes, s.Clickable, s.Scrollable)
}

// Explicit on-device smoke check. No HTTP request and no app interaction.
func TestPhoneReclaimPayload(t *testing.T) {
	if os.Getenv("PHONE2_TEST_DEVICE") != "1" {
		t.Skip("requires the experiment phone")
	}
	var s resource.Sampler
	s.Sample()
	time.Sleep(time.Second)
	r := predict.Request{}
	r.Memory.Reclaim = s.Sample()
	if r.Memory.Reclaim == nil {
		t.Fatal("missing vmstat evidence")
	}
	b, err := predict.Build(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	var result struct{ Memory resource.Memory }
	if err = json.Unmarshal(b, &result); err != nil || result.Memory.Reclaim == nil || *result.Memory.Reclaim != *r.Memory.Reclaim {
		t.Fatalf("serialized window mismatch: %v", err)
	}
	t.Logf("reclaim window: %+v", *result.Memory.Reclaim)
}
