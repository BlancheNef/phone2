package behavior

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/BlancheNef/phone2/src/trajectory"
)

func TestLocalBehaviorLifecycle(t *testing.T) {
	dir := t.TempDir()
	p := &trajectory.Snapshot{Trajectory: []trajectory.Visit{{Location: trajectory.Location{Bundle: "demo.reader"}}}}
	p.Event.Type = "app_changed"
	src := p.Trajectory[len(p.Trajectory)-1].Bundle
	p.Current.Bundle = "demo.viewer"
	for i := 0; i < 2; i++ {
		j, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		if err = j.Record(*p, time.Unix(int64(100+i), 0), false); err != nil {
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
	if err := Refresh(t.Context(), dir, server.URL+"/predict"); err != nil {
		t.Fatal(err)
	}
	fail = true
	if err := Refresh(t.Context(), dir, server.URL+"/predict"); err == nil {
		t.Fatal("expected failure")
	}
	got, err := MatchingRules(dir, *p)
	if err != nil || len(got) != 1 {
		t.Fatal(got, err)
	}
	p.Event.Type = "page_changed"
	got, err = MatchingRules(dir, *p)
	if err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "rules.json")); err != nil {
		t.Fatal(err)
	}
}
