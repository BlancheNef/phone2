package main

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/BlancheNef/phone2/src/observe"
	"github.com/BlancheNef/phone2/src/predict"
)

// Optional paid integration test. The driver supplies the original request JSON
// and only foreground/error events observed by its recorded issue time.
func TestReplayFeedbackHTTP(t *testing.T) {
	dir := os.Getenv("PHONE2_FEEDBACK_REPLAY_DIR")
	if dir == "" {
		t.Skip("private replay inputs required")
	}
	url := os.Getenv("PHONE2_PREDICT_URL")
	if url == "" {
		t.Fatal("no replay server")
	}
	f, err := os.Open(filepath.Join(dir, "inputs.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	out, err := os.OpenFile(filepath.Join(dir, "results.jsonl"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	enc := json.NewEncoder(out)
	type answer struct {
		id    uint64
		ready int64
		body  []byte
	}
	var pending []answer
	s := predict.NewSender(url)
	scan := bufio.NewScanner(f)
	scan.Buffer(make([]byte, 4096), 512*1024)
	for scan.Scan() {
		var row struct {
			ID      int
			At      int64
			Request predict.Request
			Events  []struct {
				At     int64
				Bundle string
				Gap    bool
			}
		}
		if err := json.Unmarshal(scan.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		future := pending[:0]
		for _, a := range pending {
			if a.ready > row.At {
				future = append(future, a)
				continue
			}
			if err := s.RememberAt(a.id, a.body, a.ready); err != nil {
				t.Fatal(err)
			}
		}
		pending = future
		for _, e := range row.Events {
			var events []observe.Event
			if e.Bundle != "" {
				events = append(events, observe.Event{Kind: "app_changed", At: time.UnixMilli(e.At), Focus: observe.Foreground{Bundle: e.Bundle}})
			}
			s.Sample(events, e.At-1, e.At, e.Gap)
		}
		s.Prepare(&row.Request, row.At)
		body, err := row.Request.Encode()
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		s.CaptureCandidates(row.Request.Current.ID, body)
		reply, err := s.Post(t.Context(), body)
		elapsed := time.Since(start).Milliseconds()
		result := map[string]any{"id": row.ID, "elapsed_ms": elapsed, "feedback": row.Request.Feedback}
		if err != nil {
			result["error"] = err.Error()
		} else {
			result["reply"] = json.RawMessage(reply)
			pending = append(pending, answer{row.Request.Current.ID, row.At + elapsed, reply})
		}
		if err := enc.Encode(result); err != nil {
			t.Fatal(err)
		}
	}
	if err := scan.Err(); err != nil {
		t.Fatal(err)
	}
}
