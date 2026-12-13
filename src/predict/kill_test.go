package predict

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/BlancheNef/phone2/src/observe"
	"github.com/BlancheNef/phone2/src/resource"
)

func killRequest() Request {
	p := priorRequest(8, "demo.notes", "demo.calc")
	p.Recent = []string{"demo.calc", "demo.removed", "demo.notes", "com.ohos.sceneboard", "demo.inputmethod", "com.huawei.hmos.settings", "demo.calc"}
	p.Installed = []string{"demo.calc", "demo.notes", "demo.clock", "com.ohos.sceneboard", "demo.inputmethod", "com.huawei.hmos.settings"}
	p.Memory.Reclaim = &resource.Window{WindowMS: 9000, DirectScan: 12}
	p.KillCandidates = killCandidates(p.Current.Bundle, p.Recent, p.Installed, p.Memory)
	return p
}

func TestKillCandidates(t *testing.T) {
	p := killRequest()
	if !slices.Equal(p.KillCandidates, []string{"demo.calc"}) {
		t.Fatal(p.KillCandidates)
	}
	for _, window := range []*resource.Window{nil, {WindowMS: 9000, FileRefault: 200}, {DirectScan: 1}} {
		p.Memory.Reclaim = window
		p.KillCandidates = killCandidates(p.Current.Bundle, p.Recent, p.Installed, p.Memory)
		raw, err := p.Encode()
		var body map[string]any
		if err != nil || json.Unmarshal(raw, &body) != nil || body["kill_candidates"] != nil {
			t.Fatal("unexpected kill candidates", string(raw), err)
		}
	}
}

const killReply = `{"action":"kill","target":"demo.calc","considered_target":"demo.calc","reason":"test","scene":{"task":"check","alternative":"other","check_next":"return"}}`

func TestKillFeedback(t *testing.T) {
	for _, tc := range []struct {
		at, now int64
		want    string
	}{
		{1500, 4000, "before_reply"}, {4000, 5000, "returned_in_window"}, {0, 48000, "not_observed_in_window"},
	} {
		s := NewSender("")
		p := killRequest()
		s.Prepare(&p, 1000)
		raw, err := p.Encode()
		if err != nil {
			t.Fatal(err)
		}
		s.CaptureCandidates(8, raw)
		if tc.at > 0 && tc.at <= 2000 {
			s.Sample([]observe.Event{sampleEntry(tc.at, "demo.calc")}, 1000, tc.at, false)
		}
		if err := s.RememberAt(8, []byte(killReply), 2000); err != nil {
			t.Fatal(err)
		}
		if tc.at > 2000 {
			s.Sample([]observe.Event{sampleEntry(tc.at, "demo.calc")}, 2000, tc.now, false)
		}
		q := priorRequest(9, "demo.calc", "demo.notes")
		s.Prepare(&q, tc.now)
		if q.LastDecision == nil || q.LastDecision.Status != "not_executed" || q.LastDecision.Action != "kill" ||
			q.Feedback == nil || q.Feedback.Resource.Outcome != tc.want || q.Feedback.Resource.Action != "kill" ||
			q.Feedback.Resource.Target != "demo.calc" {
			t.Fatalf("unexpected kill feedback %+v %+v", q.LastDecision, q.Feedback)
		}
	}
}

func TestKillRejectsUnadvertisedOrMismatchedTarget(t *testing.T) {
	s := NewSender("")
	p := killRequest()
	s.Prepare(&p, 1000)
	if s.RememberAt(8, []byte(killReply), 2000) == nil {
		t.Fatal("no captured list")
	}
	p.KillCandidates = []string{"demo.notes", "demo.removed", "demo.clock", "com.ohos.sceneboard"}
	raw, _ := p.Encode()
	s.CaptureCandidates(8, raw)
	for _, app := range append(p.KillCandidates, "demo.calc", "") {
		reply, _ := json.Marshal(map[string]string{"action": "kill", "target": app, "considered_target": app})
		if s.RememberAt(8, reply, 2000) == nil {
			t.Fatal(app)
		}
	}
	p.KillCandidates = []string{"demo.calc"}
	raw, _ = p.Encode()
	s.CaptureCandidates(8, raw)
	if s.RememberAt(8, []byte(`{"action":"kill","target":"demo.calc","considered_target":"demo.notes"}`), 2000) == nil ||
		s.RememberAt(9, []byte(killReply), 2000) == nil || s.last != nil || s.feedback[0].ready != 0 {
		t.Fatal("invalid kill polluted feedback")
	}
}
