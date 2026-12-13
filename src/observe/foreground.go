package observe

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

type Foreground struct {
	WindowID string
	PID      int
	Bundle   string
}

var bundleName = regexp.MustCompile(`^[A-Za-z0-9_]+(\.[A-Za-z0-9_]+)+$`)

func CurrentForeground(ctx context.Context) (Foreground, error) {
	return foregroundWithDisplay(ctx, nil)
}

type displayState struct {
	size    image.Point
	blocked bool
}

func foregroundWithDisplay(ctx context.Context, display *displayState) (Foreground, error) {
	out, err := exec.CommandContext(ctx, "/bin/hidumper", "-s", "WindowManagerService", "-a", "-a").Output()
	if err != nil {
		return Foreground{}, fmt.Errorf("读取窗口表: %w", err)
	}

	// Focus window 给出 WinId；在同一份窗口表里查它对应的 Pid。
	lines := strings.Split(string(out), "\n")
	if display != nil {
		*display = displayFrom(lines)
	}
	var windowID string
	for _, line := range lines {
		if value, ok := strings.CutPrefix(strings.TrimSpace(line), "Focus window:"); ok {
			windowID = strings.TrimSpace(value)
			break
		}
	}
	if windowID == "" {
		return Foreground{}, fmt.Errorf("未读到焦点窗口")
	}
	for _, line := range lines {
		fields := strings.Fields(line)
		// WindowName  DisplayId  Pid  WinId  Type ...
		if len(fields) < 5 || fields[3] != windowID {
			continue
		}
		pid, err := strconv.Atoi(fields[2])
		if err != nil || pid <= 0 {
			continue
		}
		cmdline, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
		if err != nil {
			return Foreground{}, fmt.Errorf("读取进程 %d: %w", pid, err)
		}
		// cmdline 用 NUL 分隔参数；常规应用的主进程名就是包名。
		first, _, _ := bytes.Cut(cmdline, []byte{0})
		name := string(first)
		if !bundleName.MatchString(name) {
			return Foreground{}, fmt.Errorf("窗口 %s 的进程名 %q 无法识别为包名", windowID, name)
		}
		return Foreground{WindowID: windowID, PID: pid, Bundle: name}, nil
	}
	return Foreground{}, fmt.Errorf("窗口表里没有焦点窗口 %s 的进程记录", windowID)
}

func ValidBundle(name string) bool { return bundleName.MatchString(name) }
