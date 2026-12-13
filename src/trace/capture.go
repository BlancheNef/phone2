package trace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

func hitrace(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	data, err := exec.CommandContext(ctx, "/bin/hitrace", args...).CombinedOutput()
	return strings.TrimSpace(string(data)), err
}

// Capture streams the trace until the caller cancels or the output fails.
func Capture(ctx context.Context, emit func(map[string]any) error) (err error) {
	out, err := hitrace(ctx, "--trace_begin", "-b", "8192", "ability", "app", "graphic", "window")
	if err != nil || !strings.Contains(out, "OpenRecording done") {
		return fmt.Errorf("开始 HiTrace 失败 (%v): %s", err, out)
	}
	defer func() {
		if out, stopErr := hitrace(context.Background(), "--trace_finish_nodump"); stopErr != nil {
			err = errors.Join(err, fmt.Errorf("结束 HiTrace: %w (%s)", stopErr, out))
		}
	}()
	// trace_pipe 在空闲时阻塞。取消 cat 可使解析协程即使没有新帧也能退出。
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(child, "/bin/cat", "/sys/kernel/debug/tracing/trace_pipe")
	stream, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	var archive *os.File
	if path := os.Getenv("PHONE2_STARTUP_TRACE_FILE"); path != "" {
		archive, err = os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			cancel()
			_ = cmd.Wait()
			return err
		}
		defer func() { err = errors.Join(err, archive.Close()) }()
	}
	err = parse(stream, emit, true, archive)
	if err != nil {
		cancel()
	}
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return err
	}
	return errors.Join(err, waitErr)
}
