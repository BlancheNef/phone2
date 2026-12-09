package action

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPackageReadBudget(t *testing.T) {
	path := filepath.Join(t.TempDir(), "entry.hap")
	if err := os.WriteFile(path, make([]byte, 2*zipTailBytes), 0600); err != nil {
		t.Fatal(err)
	}
	for _, limit := range []int64{0, 30, zipTailBytes + 10, maxPrewarmBytes} {
		got, err := readHAP(path, limit)
		if err != nil || got != min(limit, 2*zipTailBytes) {
			t.Fatalf("limit=%d bytes=%d err=%v", limit, got, err)
		}
	}
	if !allowedHAP("/data/app/el1/bundle/public/demo.calc/entry.hap", "demo.calc") ||
		allowedHAP("/data/app/el1/bundle/public/demo.other/entry.hap", "demo.calc") ||
		allowedHAP("/system/etc/config.xml", "demo.calc") {
		t.Fatal("unexpected HAP path selection")
	}
}
