package predict

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/BlancheNef/phone2/src/observe"
	"github.com/BlancheNef/phone2/src/trajectory"
)

func priorRequest(id uint64, current, previous string) Request {
	return NewRequest(trajectory.Snapshot{Current: trajectory.Location{ID: id, Bundle: current},
		Trajectory: []trajectory.Visit{{Location: trajectory.Location{ID: id - 1, Bundle: previous}}}})
}

func sampleEntry(t int64, b string) observe.Event {
	return observe.Event{Kind: "app_changed", At: time.UnixMilli(t), Focus: observe.Foreground{Bundle: b}}
}

func TestFeedbackWindow(t *testing.T) {
	for _, c := range []struct {
		name     string
		observed int64
		gap      bool
		now      int64
		want     string
	}{
		{"on time", 5000, false, 8000, "returned_in_window"},
		{"in flight", 2000, false, 8000, "before_reply"},
		{"at deadline", 48000, false, 50000, "returned_in_window"},
		{"after deadline", 48001, false, 50000, "not_observed_in_window"},
		{"waiting", 0, false, 3200, "pending"}, {"expired", 0, false, 48000, "not_observed_in_window"},
		{"interrupted", 0, true, 50000, "unknown_gap"}, {"positive despite gap", 5000, true, 8000, "returned_in_window"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := NewSender("")
			first := priorRequest(60, "notes", "calc")
			s.Prepare(&first, 1000)
			if first.Feedback != nil {
				t.Fatal("cold start")
			}
			if err := s.RememberAt(60, []byte(`{"action":"none","target":"","considered_target":"calc","reason":"may edit","scene":{"task":"write","alternative":"consult","check_next":"editor or return"}}`), 3000); err != nil {
				t.Fatal(err)
			}
			var events []observe.Event
			if c.observed > 0 {
				events = append(events, sampleEntry(c.observed, "calc"))
			}
			s.feedback.sample(events, 2800, c.now, c.gap)
			next := priorRequest(61, "calc", "notes")
			s.Prepare(&next, c.now)
			f := next.Feedback
			if f == nil || f.ForVisit != 60 || f.Scene.Check != "editor or return" || f.Resource.Outcome != c.want ||
				f.Resource.Action != "none" || f.Resource.Target != "calc" {
				t.Fatalf("%+v", f)
			}
			if v := f.Resource.ReturnOffset; v != nil && *v != c.observed-3000 {
				t.Fatal(*v)
			}
		})
	}
}

func TestFeedbackCanAbstainWithoutTargetAndIgnoresLegacy(t *testing.T) {
	s := NewSender("")
	a := priorRequest(8, "notes", "calc")
	s.Prepare(&a, 100)
	raw := []byte(`{"action":"none","target":"","reason":"unclear","scene":{"task":"read"}}`)
	if err := s.RememberAt(8, raw, 200); err != nil {
		t.Fatal(err)
	}
	b := priorRequest(9, "calc", "notes")
	s.Prepare(&b, 250)
	if b.Feedback != nil {
		t.Fatal("invented a forecast")
	}
	var payload map[string]any
	json.Unmarshal(raw, &payload)
	payload["considered_target"] = ""
	body, _ := json.Marshal(payload)
	s.RememberAt(9, body, 300)
	c := priorRequest(10, "notes", "calc")
	s.Prepare(&c, 400)
	if c.Feedback == nil || c.Feedback.Resource.Outcome != "no_target" {
		t.Fatal(c.Feedback)
	}
}

// Device clock offsets from live requests 58 and 59. The forecast fields are
// a fixture; the original API did not return check_next or considered_target.
func TestNotesReturnWithLiveTiming(t *testing.T) {
	s := NewSender("")
	p := priorRequest(60, "notes", "calc")
	s.Prepare(&p, 0)
	if err := s.RememberAt(60, []byte(`{"action":"none","target":"","considered_target":"calc","reason":"may edit","scene":{"task":"edit","alternative":"look up","check_next":"editor vs returning"}}`), 2994); err != nil {
		t.Fatal(err)
	}
	s.feedback.sample([]observe.Event{sampleEntry(23630, "calc")}, 23000, 23630, false)
	q := priorRequest(61, "calc", "notes")
	s.Prepare(&q, 24769)
	f := q.Feedback
	if f == nil || f.Resource.Outcome != "returned_in_window" || f.Resource.Target != "calc" ||
		f.Resource.ReturnOffset == nil || *f.Resource.ReturnOffset != 20636 || f.ForVisit != 60 {
		t.Fatalf("%+v", f)
	}
}

func TestFeedbackUsesNewestAvailableRelevantVisit(t *testing.T) {
	s := NewSender("")
	raw := []byte(`{"action":"none","target":"","considered_target":"calc","scene":{"task":"check budget"}}`)
	a := priorRequest(1, "notes", "x")
	s.Prepare(&a, 100)
	b := priorRequest(2, "music", "notes")
	s.Prepare(&b, 200)
	c := priorRequest(3, "video", "music")
	s.Prepare(&c, 300)
	s.RememberAt(2, []byte(`{"action":"none","target":"","considered_target":"","scene":{"task":"listen"}}`), 320)
	s.RememberAt(1, raw, 330)
	d := priorRequest(4, "calc", "video")
	d.Trajectory = []trajectory.Visit{{Location: a.Current}, {Location: b.Current}, {Location: c.Current}}
	s.Prepare(&d, 340)
	if d.Feedback == nil || d.Feedback.ForVisit != 1 || d.LastDecision.ForVisit != 2 {
		t.Fatalf("%+v", d)
	}
}

func TestObservedReturnIndependentOfConsideredTarget(t *testing.T) {
	s := NewSender("")
	p := priorRequest(60, "notes", "calc")
	s.Prepare(&p, 100)
	s.CaptureCandidates(60, []byte(`{"recently_visible":["notes","calc","shop","removed"],"installed":["notes","calc","shop"]}`))
	raw := []byte(`{"action":"none","target":"","considered_target":"shop","scene":{"task":"look up"}}`)
	if err := s.RememberAt(60, raw, 3100); err != nil {
		t.Fatal(err)
	}
	s.feedback.sample([]observe.Event{sampleEntry(3200, "removed"), sampleEntry(3500, "notes"),
		sampleEntry(23900, "calc")}, 3100, 23900, false)
	q := priorRequest(61, "calc", "notes")
	s.Prepare(&q, 25000)
	f := q.Feedback.Resource
	if f.Target != "shop" || f.Outcome != "pending" || f.ObservedReturn == nil ||
		f.ObservedReturn.Bundle != "calc" || f.ObservedReturn.Offset != 20800 {
		t.Fatalf("%+v", f)
	}
}
