package action

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestKillSkipsUnverifiedTarget(t *testing.T) {
	blocked := errors.New("returned_too_late")
	check := func(context.Context) error { return blocked }
	if got, err := Run(t.Context(), "kill", "demo.calc", "", check); got != "" || !errors.Is(err, blocked) {
		t.Fatalf("foreground guard: result=%q err=%v", got, err)
	}
	if _, err := Run(t.Context(), "kill", "demo.calc", "", nil); err == nil {
		t.Fatal("missing foreground check")
	}
	for _, target := range []string{"", "123", "demo.calc -p 1", "demo.*"} {
		if _, err := Run(t.Context(), "kill", target, "", check); err == nil || errors.Is(err, blocked) {
			t.Fatalf("invalid target reached foreground check: %q", target)
		}
	}
}

func TestForceStopChecksSystemResponse(t *testing.T) {
	for _, tc := range []struct {
		name, output string
		err          error
		success      bool
	}{
		{"success", "force stop process successfully.\r\n", nil, true},
		{"exit zero but rejected", "error: failed to force stop process.\nError Code:10104002", nil, false},
		{"no confirmation", "", nil, false},
		{"command failed", "force stop process successfully.", context.DeadlineExceeded, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checked, called := false, false
			check := func(context.Context) error { checked = true; return nil }
			run := func(_ context.Context, cmd string, args ...string) ([]byte, error) {
				if !checked || called || cmd != "aa" || !slices.Equal(args, []string{"force-stop", "demo.calc"}) {
					t.Fatalf("unexpected command: %q %q", cmd, args)
				}
				called = true
				return []byte(tc.output), tc.err
			}
			got, err := forceStop(t.Context(), "demo.calc", check, run)
			if !called || (err == nil) != tc.success || (got == "force_stop_accepted") != tc.success {
				t.Fatalf("result=%q err=%v", got, err)
			}
		})
	}
}

func TestForceStopCancellationAfterCheck(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	check := func(context.Context) error { cancel(); return nil }
	_, err := forceStop(ctx, "demo.calc", check, func(context.Context, string, ...string) ([]byte, error) {
		t.Fatal("cancelled action ran")
		return nil, nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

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
