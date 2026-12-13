package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/BlancheNef/phone2/src/action"
	"github.com/BlancheNef/phone2/src/observe"
	"github.com/BlancheNef/phone2/src/trace"
)

// The experiment commands write only report.py-compatible JSONL to stdout.
func experiment(ctx context.Context, args []string, out io.Writer) error {
	encoder := json.NewEncoder(out)
	emit := func(row map[string]any) error {
		row["time"] = time.Now().UTC().Format(time.RFC3339Nano)
		return encoder.Encode(row)
	}
	switch args[0] {
	case "trace":
		if len(args) == 1 {
			return trace.Capture(ctx, emit)
		}
		if len(args) != 3 || args[1] != "replay" {
			return fmt.Errorf("用法: observe trace [replay <trace-file>]")
		}
		f, err := os.Open(args[2])
		if err != nil {
			return err
		}
		defer f.Close()
		return trace.Parse(f, emit)
	case "action":
		if len(args) != 3 {
			return fmt.Errorf("用法: observe action <retain|prewarm|kill> <bundle>")
		}
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		kind, target := args[1], args[2]
		errLate := errors.New("returned_too_late")
		check := func(ctx context.Context) error {
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			focus, err := observe.CurrentForeground(ctx)
			if err != nil {
				return err
			}
			if focus.Bundle == target {
				return errLate
			}
			return nil
		}
		result, err := action.Run(ctx, kind, target, filepath.Dir(exe), check)
		if errors.Is(err, errLate) {
			result, err = "returned_too_late", nil
		}
		if err != nil {
			result = "action_error"
		}
		logErr := emit(map[string]any{"event": "decision", "action": kind, "target": target, "result": result})
		return errors.Join(err, logErr)
	default:
		return fmt.Errorf("未知命令 %q", args[0])
	}
}
