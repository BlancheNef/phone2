package trace

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStartupArchiveReplays(t *testing.T) {
	f, err := os.Open("../../tests/testdata/calculator.ftrace")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	out, err := os.Create(filepath.Join(t.TempDir(), "startup.ftrace"))
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	if err := parse(f, func(map[string]any) error { return nil }, false, out); err != nil {
		t.Fatal(err)
	}
	out.Seek(0, 0)
	matched := 0
	err = Parse(out, func(row map[string]any) error {
		if row["bundle"] == "demo.calc" && row["startup_ms"] == float64(125) {
			matched++
		}
		return nil
	})
	if err != nil || matched != 1 {
		t.Fatal(matched, err)
	}
}
