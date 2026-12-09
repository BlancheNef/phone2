package tests

import (
	"encoding/json"
	"os/exec"
	"testing"
	"time"
)

// 从命令行回放一份合成 trace，验证输出可直接作为实验记录使用。
func TestTraceReplayCLI(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), "go", "run", "../src", "trace", "replay", "testdata/calculator.ftrace")
	stdout, err := cmd.Output()
	if err != nil {
		if e, ok := err.(*exec.ExitError); ok {
			t.Logf("stderr: %s", e.Stderr)
		}
		t.Fatal(err)
	}
	var row struct {
		Event     string    `json:"event"`
		Bundle    string    `json:"bundle"`
		StartupMS float64   `json:"startup_ms"`
		Time      time.Time `json:"time"`
	}
	if err := json.Unmarshal(stdout, &row); err != nil {
		t.Fatalf("invalid replay record: %v\n%s", err, stdout)
	}
	if row.Event != "startup" || row.Bundle != "demo.calc" || row.StartupMS != 125 || row.Time.IsZero() {
		t.Fatalf("unexpected replay record: %+v", row)
	}
}
