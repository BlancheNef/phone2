package trace

import (
	"errors"
	"strings"
	"testing"
)

func TestMatchAndLostEvents(t *testing.T) {
	const start = "app-10 [001] ... 1.000: tracing_mark_write: B|10|H:[abc,0]#AbilityManagerService::StartAbility()\n" +
		"app-10 [001] ... 1.001: tracing_mark_write: B|10|H:[abc,0]#IconStart demo.calc\n" +
		"app-10 [001] ... 1.002: tracing_mark_write: B|10|H:[abc,0]#IconStart pid 88\n"
	const frame = "rs-20 [001] ... 1.020: tracing_mark_write: B|20|H:RenderFrame\n" +
		"rs-20 [001] ... 1.021: tracing_mark_write: B|20|H:RSJankStats::ReportEventFirstFrame app pid 88\n" +
		"rs-20 [001] ... 1.022: tracing_mark_write: E|20\n" +
		"rs-20 [001] ... 1.125: tracing_mark_write: E|20\n"
	for _, lost := range []bool{false, true} {
		input := start
		want := "startup"
		if lost {
			input += "CPU:1 [LOST 10 EVENTS]\n"
			want = "unmatched_first_frame"
		}
		var rows []map[string]any
		err := Parse(strings.NewReader(input+frame), func(row map[string]any) error { rows = append(rows, row); return nil })
		if err != nil || len(rows) != 1 || rows[0]["event"] != want {
			t.Fatalf("lost=%t rows=%v err=%v", lost, rows, err)
		}
		if !lost && (rows[0]["startup_ms"] != 125.0 || rows[0]["bundle"] != "demo.calc") {
			t.Fatal(rows)
		}
	}
	errOutput := errors.New("output failed")
	if err := Parse(strings.NewReader(start+frame), func(map[string]any) error { return errOutput }); !errors.Is(err, errOutput) {
		t.Fatal(err)
	}
	// The old frame has no matching E. A later RenderFrame on the same
	// thread must still yield its own end timestamp.
	broken := "rs-20 [001] ... 0.010: tracing_mark_write: B|20|H:RenderFrame\n" +
		"rs-20 [001] ... 0.012: tracing_mark_write: B|20|H:child\n"
	var rows []map[string]any
	err := Parse(strings.NewReader(broken+start+frame), func(row map[string]any) error {
		rows = append(rows, row)
		return nil
	})
	if err != nil || len(rows) != 1 || rows[0]["startup_ms"] != 125.0 {
		t.Fatalf("stale frame: %v %v", rows, err)
	}
}
