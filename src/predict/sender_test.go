package predict

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/BlancheNef/phone2/src/trajectory"
)

func TestSlowPredictionAllowsNextTransition(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	received := make(chan string, 2)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/predict" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("unexpected request: %s %s %s", r.Method, r.URL.Path, r.Header)
		}
		body, _ := io.ReadAll(r.Body)
		received <- string(body)
		select {
		case <-release:
		case <-ctx.Done():
		}
		fmt.Fprint(w, `{"action":"none","target":""}`)
	}))
	defer server.Close()
	s := NewSender(server.URL + "/predict")
	defer s.pending.Wait()
	defer close(release)
	startBuild := make(chan struct{})
	s.build = func(ctx context.Context, p Request) ([]byte, error) {
		select {
		case <-startBuild:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return fmt.Appendf(nil, `{"foreground":%q,"trigger":%q,"recently_visible":[%q]}`, p.Current.Bundle, p.Event.Type, p.Recent[0]), nil
	}
	recent := []string{"app.one"}
	s.Submit(ctx, NewRequest(trajectory.Snapshot{Event: trajectory.Transition{Type: "app_changed"}, Current: trajectory.Location{ID: 2, Bundle: "app.one"}, Recent: []string{recent[0]}}))
	recent[0] = "app.two"
	close(startBuild)
	for _, want := range []string{
		`{"foreground":"app.one","trigger":"app_changed","recently_visible":["app.one"]}`,
		`{"foreground":"app.two","trigger":"page_changed","recently_visible":["app.two"]}`,
	} {
		select {
		case got := <-received:
			if got != want {
				t.Fatalf("got %s want %s", got, want)
			}
		case <-ctx.Done():
			t.Fatal("slow prediction blocked subsequent work")
		}
		if strings.Contains(want, "app.one") {
			s.Submit(ctx, NewRequest(trajectory.Snapshot{Event: trajectory.Transition{Type: "page_changed"}, Current: trajectory.Location{ID: 3, Bundle: "app.two"}, Recent: recent}))
		}
	}
}

func TestCloudReply(t *testing.T) {
	for _, tc := range []struct {
		status  int
		body    string
		success bool
	}{
		{200, "{\n\"action\": \"retain\", \"target\": \"demo.app\"}", true},
		{502, `{"error":"prediction_failed"}`, false}, {200, "unexpected", false},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			fmt.Fprint(w, tc.body)
		}))
		s := NewSender(server.URL + "/predict")
		got, err := s.Post(t.Context(), []byte("{}"))
		server.Close()
		if (err == nil) != tc.success || (tc.success && string(got) != `{"action":"retain","target":"demo.app"}`) {
			t.Fatalf("HTTP %d: %s, %v", tc.status, got, err)
		}
	}
}

func TestLateDecisionKeepsNewerVisit(t *testing.T) {
	s := NewSender("")
	if err := s.remember(3, []byte(`{"action":"retain","target":"demo.calc"}`)); err != nil {
		t.Fatal(err)
	}
	if err := s.remember(2, []byte(`{"action":"none","target":""}`)); err != nil {
		t.Fatal(err)
	}
	if s.last.ForVisit != 3 || s.last.Target != "demo.calc" || s.last.Status != "not_executed" {
		t.Fatalf("unexpected last decision %+v", s.last)
	}
}
