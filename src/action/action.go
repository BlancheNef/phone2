// Package action implements explicit, device-local resource actions.
package action

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	// RetainDuration also defines the revisit interval used by the behavior learner.
	RetainDuration          = 45 * time.Second
	adjustmentStep          = 100
	minBackgroundAdjustment = 200
	maxPrewarmBytes         = 12 << 20
	zipTailBytes            = 128 << 10
)

var packageName = regexp.MustCompile(`^[A-Za-z0-9_]+(\.[A-Za-z0-9_]+)+$`)
var hapPath = regexp.MustCompile(`"hapPath"\s*:\s*"([^"]+\.hap)"`)

func command(ctx context.Context, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "/bin/"+name, args...).Output()
}

// Run rechecks device state through check immediately before the action.
// A retain call holds the lease until expiry or cancellation.
func Run(ctx context.Context, kind, bundle, dir string, check func(context.Context) error) (string, error) {
	return RunObserved(ctx, kind, bundle, dir, check, nil)
}

// A verified lease starts before the delayed restore. Report the two independently.
func RunObserved(ctx context.Context, kind, bundle, dir string, check func(context.Context) error, applied func(string)) (string, error) {
	if !packageName.MatchString(bundle) {
		return "", fmt.Errorf("无效的应用包名 %q", bundle)
	}
	switch kind {
	case "kill":
		return forceStop(ctx, bundle, check, command)
	case "retain":
		return retain(ctx, bundle, dir, check, applied)
	case "prewarm":
		data, err := command(ctx, "bm", "dump", "-n", bundle)
		if err != nil {
			return "", err
		}
		if err := check(ctx); err != nil {
			return "", err
		}
		seen := map[string]bool{}
		var total int64
		for _, m := range hapPath.FindAllStringSubmatch(string(data), -1) {
			path, err := filepath.EvalSymlinks(m[1])
			if err != nil || seen[path] || !allowedHAP(path, bundle) {
				continue
			}
			if err := ctx.Err(); err != nil {
				return "", err
			}
			seen[path] = true
			n, err := readHAP(path, maxPrewarmBytes-total)
			total += n
			if err != nil {
				return "", err
			}
			if total == maxPrewarmBytes {
				break
			}
		}
		if total == 0 {
			return "no_readable_installed_hap", nil
		}
		return fmt.Sprintf("hap_bytes_%d", total), nil
	default:
		return "", fmt.Errorf("未知动作 %q", kind)
	}
}

// 按包名请求系统停止应用，避免按可能已复用的 PID 直接发送信号。
func forceStop(ctx context.Context, bundle string, check func(context.Context) error,
	run func(context.Context, string, ...string) ([]byte, error)) (string, error) {
	if check == nil {
		return "", errors.New("kill 需要复核前台应用")
	}
	if err := check(ctx); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	out, err := run(ctx, "aa", "force-stop", bundle)
	if err != nil {
		return "", fmt.Errorf("aa force-stop: %w", err)
	}
	// 这台设备上，缺少目标应用时 aa 也会以 0 退出。
	if strings.TrimSpace(string(out)) != "force stop process successfully." {
		first, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
		return "", fmt.Errorf("系统未确认停止 %s: %.200q", bundle, first)
	}
	return "force_stop_accepted", nil
}

func allowedHAP(path, bundle string) bool {
	if filepath.Ext(path) != ".hap" {
		return false
	}
	for _, root := range []string{"/system/", "/sys_prod/", "/product/", "/chip_prod/", "/data/app/el1/bundle/public/" + bundle + "/"} {
		if strings.HasPrefix(path, root) {
			return true
		}
	}
	return false
}

func readHAP(path string, limit int64) (int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return 0, err
	}
	tail := min(int64(zipTailBytes), st.Size(), limit)
	n, err := io.CopyN(io.Discard, io.NewSectionReader(f, st.Size()-tail, tail), tail)
	if err != nil {
		return n, err
	}
	head, err := io.CopyN(io.Discard, f, min(st.Size()-tail, limit-tail))
	return n + head, err
}

type lease struct {
	PID, Before, Applied int
	Bundle, Start        string
}

func (l lease) process() (*os.Root, error) {
	proc, err := os.OpenRoot(fmt.Sprintf("/proc/%d", l.PID))
	if err != nil {
		return nil, err
	}
	name, err := proc.ReadFile("cmdline")
	if err != nil {
		proc.Close()
		return nil, err
	}
	stat, err := proc.ReadFile("stat")
	if err != nil {
		proc.Close()
		return nil, err
	}
	args, _, _ := strings.Cut(string(name), "\x00")
	end := strings.LastIndex(string(stat), ")")
	fields := strings.Fields(string(stat)[end+1:])
	if end < 0 || len(fields) < 20 || args != l.Bundle || fields[19] != l.Start {
		proc.Close()
		return nil, os.ErrNotExist
	}
	return proc, nil
}

func restore(path string) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var l lease
	if err := json.Unmarshal(data, &l); err != nil {
		return err
	}
	proc, err := l.process()
	if err == nil {
		defer proc.Close()
		value, err := proc.ReadFile("oom_score_adj")
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if strings.TrimSpace(string(value)) == strconv.Itoa(l.Applied) {
			if err := proc.WriteFile("oom_score_adj", []byte(strconv.Itoa(l.Before)), 0600); err != nil {
				return err
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Remove(path)
}

// Background requires one matching process with unprotected background priority.
func Background(ctx context.Context, bundle string) bool {
	if !packageName.MatchString(bundle) {
		return false
	}
	raw, err := command(ctx, "pidof", bundle)
	pids := strings.Fields(string(raw))
	if err != nil || len(pids) != 1 {
		return false
	}
	pid, err := strconv.Atoi(pids[0])
	if err != nil || pid <= 0 {
		return false
	}
	proc, err := os.OpenRoot(fmt.Sprintf("/proc/%d", pid))
	if err != nil {
		return false
	}
	defer proc.Close()
	name, err := proc.ReadFile("cmdline")
	if err != nil || strings.SplitN(string(name), "\x00", 2)[0] != bundle {
		return false
	}
	value, err := proc.ReadFile("oom_score_adj")
	if err != nil {
		return false
	}
	adj, err := strconv.Atoi(strings.TrimSpace(string(value)))
	return err == nil && adj >= minBackgroundAdjustment
}

func retain(ctx context.Context, bundle, dir string, check func(context.Context) error, applied func(string)) (result string, err error) {
	unlock, err := lock(dir)
	if err != nil {
		return "", err
	}
	defer unlock()
	path := filepath.Join(dir, "lease.json")
	if err := restore(path); err != nil {
		return "", err
	}
	raw, err := command(ctx, "pidof", bundle)
	pids := strings.Fields(string(raw))
	if err != nil || len(pids) != 1 {
		return "no_single_live_process", nil
	}
	pid, err := strconv.Atoi(pids[0])
	if err != nil || pid <= 0 {
		return "", fmt.Errorf("无效 PID %q", pids[0])
	}
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return "", err
	}
	end := strings.LastIndex(string(stat), ")")
	fields := strings.Fields(string(stat)[end+1:])
	if end < 0 || len(fields) < 20 {
		return "", fmt.Errorf("无效的进程 stat")
	}
	l := lease{PID: pid, Bundle: bundle, Start: fields[19]}
	proc, err := l.process()
	if err != nil {
		return "", err
	}
	defer proc.Close()
	if err := check(ctx); err != nil {
		return "", err
	}
	value, err := proc.ReadFile("oom_score_adj")
	if err != nil {
		return "", err
	}
	l.Before, err = strconv.Atoi(strings.TrimSpace(string(value)))
	if err != nil {
		return "", err
	}
	if l.Before < minBackgroundAdjustment {
		return "already_protected_or_unavailable", nil
	}
	l.Applied = l.Before - adjustmentStep
	data, err := json.Marshal(l)
	if err != nil {
		return "", err
	}
	if err = os.WriteFile(path+".tmp", data, 0600); err != nil {
		return "", err
	}
	if err = os.Rename(path+".tmp", path); err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, restore(path)) }()
	if err = proc.WriteFile("oom_score_adj", []byte(strconv.Itoa(l.Applied)), 0600); err != nil {
		return "", err
	}
	current, err := proc.ReadFile("oom_score_adj")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(string(current)) != strconv.Itoa(l.Applied) {
		return "adj_not_confirmed", nil
	}
	if applied != nil {
		applied(fmt.Sprintf("adj_%d_to_%d", l.Before, l.Applied))
	}
	select {
	case <-ctx.Done():
	case <-time.After(RetainDuration):
	}
	return fmt.Sprintf("adj_%d_to_%d", l.Before, l.Applied), nil
}
