package tests

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/BlancheNef/phone2/src/observe"
	"github.com/BlancheNef/phone2/src/predict"
	"github.com/BlancheNef/phone2/src/trajectory"
)

// 复现同一窗口的历史入口和返回按钮，检查两个动作是否被分到各自的停留中。
func TestInteractionSequenceAcrossPackages(t *testing.T) {
	var summary trajectory.Summary
	focus := observe.Foreground{Bundle: "demo.calc", WindowID: "198"}
	send := func(ms int64, kind, target string) *trajectory.Snapshot {
		e := observe.Event{At: time.UnixMilli(ms), Kind: kind, Focus: focus}
		if kind == "interaction" {
			e.Interaction = observe.Interaction{Action: "tap", Target: target, Count: 1}
		} else if target != "" {
			e.Tree = &observe.ControlNode{Attributes: map[string]string{"type": target, "text": "private"}}
		}
		return summary.Accept(e)
	}
	send(0, "foreground", "")
	send(100, "baseline", "NavBar")
	if send(202, "interaction", "history_entry") != nil {
		t.Fatal("tap alone triggered prediction")
	}
	first := send(481, "page_changed", "NavDestination")
	send(489, "interaction", "back")
	second := send(800, "page_changed", "NavBar")
	for i, snapshot := range []*trajectory.Snapshot{first, second} {
		if snapshot == nil {
			t.Fatal("missing page boundary", i)
		}
		raw, err := predict.NewRequest(*snapshot).Encode()
		if err != nil || bytes.Contains(raw, []byte("private")) {
			t.Fatal("unsafe or invalid request", err)
		}
		var payload struct {
			Version int                `json:"schema_version"`
			Visits  []trajectory.Visit `json:"trajectory"`
		}
		if err := json.Unmarshal(raw, &payload); err != nil || payload.Version != 2 || len(payload.Visits) != i+1 {
			t.Fatal("v2 request shape changed", err)
		}
		for j, v := range payload.Visits {
			seq := v.Activity.Sequence
			if len(seq) != 1 || seq[0].Target != []string{"history_entry", "back"}[j] {
				t.Fatalf("visit %d: %+v", v.ID, seq)
			}
		}
	}
}
