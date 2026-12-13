package main

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/BlancheNef/phone2/src/trajectory"
)

// Optional local diagnostics. Read consecutive *already filtered* v2 requests in
// requests.jsonl, and write one selection per request without calling any service.
func TestReplayEarlierVisits(t *testing.T) {
	dir := os.Getenv("PHONE2_CONTEXT_REPLAY_DIR")
	if dir == "" {
		t.Skip("requires private replay inputs")
	}
	f, err := os.Open(filepath.Join(dir, "requests.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	out, err := os.OpenFile(filepath.Join(dir, "earlier.jsonl"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	enc := json.NewEncoder(out)
	var h trajectory.Index
	var seen uint64
	previous := ""
	now := time.Unix(0, 0)
	scan := bufio.NewScanner(f)
	scan.Buffer(make([]byte, 4096), 256*1024)
	for scan.Scan() {
		var r trajectory.Snapshot
		if err := json.Unmarshal(scan.Bytes(), &r); err != nil || len(r.Trajectory) == 0 {
			t.Fatal("invalid trajectory", err)
		}
		for _, v := range r.Trajectory {
			if v.ID <= seen {
				continue
			}
			if v.ID != seen+1 || v.DurationMS < 0 {
				t.Fatal("missing prefix or invalid visit")
			}
			now = now.Add(time.Duration(v.DurationMS) * time.Millisecond)
			h.Add(v, previous, now)
			seen = v.ID
			previous = v.Bundle
		}
		if r.Current.ID != seen+1 {
			t.Fatal("unexpected current visit")
		}
		if err := enc.Encode(h.SelectFor(r.Trajectory[0].ID, r.Current.Bundle, previous, now)); err != nil {
			t.Fatal(err)
		}
	}
	if err := scan.Err(); err != nil {
		t.Fatal(err)
	}
}
