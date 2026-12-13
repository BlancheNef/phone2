package predict

import (
	"context"
	"github.com/BlancheNef/phone2/src/observe"
	"testing"
)

func TestLiveExecution(t *testing.T) {
	for _, tc := range []struct {
		name, reply, focus, want string
		expired                  bool
	}{
		{"retained", `{"action":"retain","target":"demo.calc"}`, "demo.notes", "executed", false},
		{"prewarmed", `{"action":"prewarm","target":"demo.calc"}`, "demo.notes", "executed", false},
		{"blocked", `{"action":"prewarm","target":"demo.clock"}`, "demo.notes", "skipped", false},
		{"late", `{"action":"retain","target":"demo.calc"}`, "demo.calc", "skipped", false},
		{"new page", `{"action":"retain","target":"demo.calc"}`, "demo.notes", "skipped", true},
		{"other app", `{"action":"retain","target":"demo.calc"}`, "demo.other", "skipped", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := NewSender("http://127.0.0.1:8888/predict")
			if err := s.EnableExecution("demo.calc,demo.notes", "", t.TempDir()); err != nil {
				t.Fatal(err)
			}
			ran := false
			s.executor.focus = func(context.Context) (observe.Foreground, error) { return observe.Foreground{Bundle: tc.focus}, nil }
			s.executor.run = func(ctx context.Context, kind, bundle, dir string, check func(context.Context) error, applied func(string)) (string, error) {
				if err := check(ctx); err != nil {
					return "", err
				}
				ran = true
				if kind == "retain" {
					applied("adj_400_to_300")
					return "adj_400_to_300", nil
				}
				return "hap_bytes_10", nil
			}
			p := killRequest()
			s.Prepare(&p, 100)
			body, _ := p.Encode()
			if err := s.RememberAt(8, []byte(tc.reply), 130); err != nil {
				t.Fatal(err)
			}
			if tc.expired {
				next := priorRequest(9, "demo.notes", "demo.notes")
				s.Prepare(&next, 150)
			}
			s.execute(t.Context(), 1, 8, body, []byte(tc.reply))
			if s.last.Status != tc.want || ran != (tc.want == "executed") {
				t.Fatalf("%+v ran=%v", s.last, ran)
			}
		})
	}
}

func TestExecutionRequiresLocalTunnelAndExplicitScope(t *testing.T) {
	for _, address := range []string{"http://example.com/predict", "http://127.0.0.1/test"} {
		if NewSender(address).EnableExecution("demo.calc", "", t.TempDir()) == nil {
			t.Fatal(address)
		}
	}
	if NewSender("http://127.0.0.1/predict").EnableExecution("demo.calc", "demo.notes", t.TempDir()) == nil {
		t.Fatal("kill outside scope")
	}
}
