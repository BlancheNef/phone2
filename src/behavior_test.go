package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSwitchCanPrecedePageByOneSample(t *testing.T) {
	e := switchEvidence{lastFocus: "demo.calendar"}
	e.see(observationEvent{kind: "app_changed"}, "demo.calendar")
	e.lastFocus = "demo.calc"
	e.see(observationEvent{kind: "baseline"}, "demo.calc")
	if !e.confirmed {
		t.Fatal("later baseline lost a confirmed boundary")
	}
	e = switchEvidence{} // gap before the next page
	e.see(observationEvent{kind: "baseline"}, "demo.calc")
	if e.confirmed {
		t.Fatal("gap manufactured a departure")
	}
}

func TestLocalBehaviorLifecycle(t *testing.T) {
	dir := t.TempDir()
	p := replayReadingVisits()
	p.Event.Type = "app_changed"
	src := p.Trajectory[len(p.Trajectory)-1].Bundle
	p.Current.Bundle = "demo.viewer"
	for i := 0; i < 2; i++ {
		j, err := openJournal(dir)
		if err != nil {
			t.Fatal(err)
		}
		if err = j.record(*p, time.Unix(int64(100+i), 0)); err != nil {
			t.Fatal(err)
		}
	}
	fail := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Sessions [][]departure
			Window   int `json:"revisit_window_seconds"`
		}
		if r.URL.Path != "/behavior" || r.Method != "POST" || json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Sessions) != 2 || req.Window != 45 {
			t.Error("incorrect offline request")
		}
		if fail {
			w.WriteHeader(503)
			return
		}
		fmt.Fprintf(w, `{"rules":[{"target":%q,"switched_to":"demo.viewer"},{"target":"demo.other","switched_to":"demo.viewer"}]}`, src)
	}))
	defer server.Close()
	if err := refreshRules(t.Context(), dir, server.URL+"/predict"); err != nil {
		t.Fatal(err)
	}
	fail = true
	if err := refreshRules(t.Context(), dir, server.URL+"/predict"); err == nil {
		t.Fatal("expected failure")
	}
	got, err := loadMatchingRules(dir, *p)
	if err != nil || len(got) != 1 {
		t.Fatal(got, err)
	}
	p.Event.Type = "page_changed"
	got, err = loadMatchingRules(dir, *p)
	if err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "rules.json")); err != nil {
		t.Fatal(err)
	}
}
