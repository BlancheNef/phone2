package main

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPhoneVisibleStructure(t *testing.T) {
	if os.Getenv("PHONE2_TEST_DEVICE") != "1" {
		t.Skip("requires device")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var tree *ControlNode
	var err error
	if path := os.Getenv("PHONE2_TEST_TREE_FILE"); path != "" {
		tree, err = loadControlTree(path)
	} else {
		var f Foreground
		f, err = currentForeground(ctx)
		if err == nil {
			tree, err = readControlTree(ctx, f.WindowID)
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	s := describePage(tree).Structure
	total := 0
	for _, n := range s.Types {
		total += n
	}
	if s.Nodes == 0 || total != s.Nodes {
		t.Fatal("inconsistent counts")
	}
	t.Logf("visible nodes=%d clickable=%d scrollable=%d", s.Nodes, s.Clickable, s.Scrollable)
}

func TestEarlierVisitsOnLivePath(t *testing.T) {
	var s contextSummary
	start := time.Unix(100, 0)
	var last *predictionRequest
	for i := 1; i <= 18; i++ {
		bundle := "demo.other"
		if i == 1 || i == 18 {
			bundle = "demo.note"
		}
		k := "app_changed"
		if i == 1 {
			k = "foreground"
		}
		at := start.Add(time.Duration(i) * time.Second)
		s.accept(observationEvent{kind: k, at: at, focus: Foreground{Bundle: bundle}})
		root := &ControlNode{Attributes: map[string]string{"type": "RichEditor", "id": "editor", "text": "private_body", "clickable": "true"}, Children: []ControlNode{
			{Attributes: map[string]string{"visible": "false", "type": "Password", "id": "hidden_text"}},
			{Attributes: map[string]string{"id": "https://example.org/private_url"}},
		}}
		last = s.accept(observationEvent{kind: "baseline", at: at, tree: root})
	}
	if last == nil || len(last.Trajectory) != 12 || len(last.Earlier) != 4 {
		t.Fatalf("history selection: %+v", last)
	}
	e := last.Earlier[0]
	if e.ID != 1 || e.EndedAgoMS != 16000 || e.Page.Structure.Nodes != 2 || e.Page.Structure.Types["RichEditor"] != 1 || e.Page.Structure.Clickable != 1 {
		t.Fatalf("earlier=%+v", e)
	}
	raw, err := last.encode()
	if err != nil || strings.Contains(string(raw), "private_") || strings.Contains(string(raw), "hidden_text") {
		t.Fatal("unexpected fields", err)
	}
	for _, v := range last.Earlier {
		if v.ID >= last.Trajectory[0].ID {
			t.Fatal("overlap")
		}
	}
	// Old details must never displace the detailed recent trajectory under the HTTP limit.
	last.Earlier[0].Page = &pageClues{Path: strings.Repeat("x", 128*1024)}
	raw, err = last.encode()
	var decoded predictionRequest
	if err != nil || json.Unmarshal(raw, &decoded) != nil || len(decoded.Earlier) != 3 || len(decoded.Trajectory) != 12 {
		t.Fatal("budget trimming", err)
	}
}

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
	var h visitIndex
	var seen uint64
	previous := ""
	now := time.Unix(0, 0)
	scan := bufio.NewScanner(f)
	scan.Buffer(make([]byte, 4096), 256*1024)
	for scan.Scan() {
		var r predictionRequest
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
			h.add(v, previous, now)
			seen = v.ID
			previous = v.Bundle
		}
		if r.Current.ID != seen+1 {
			t.Fatal("unexpected current visit")
		}
		if err := enc.Encode(h.selectFor(r.Trajectory[0].ID, r.Current.Bundle, previous, now)); err != nil {
			t.Fatal(err)
		}
	}
	if err := scan.Err(); err != nil {
		t.Fatal(err)
	}
}
