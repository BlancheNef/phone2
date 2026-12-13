package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/BlancheNef/phone2/src/behavior"
	"github.com/BlancheNef/phone2/src/observe"
	"github.com/BlancheNef/phone2/src/predict"
)

func main() {
	if len(os.Args) == 4 && os.Args[1] == "predict" && os.Args[2] == "replay" {
		if err := predict.Replay(context.Background(), os.Args[3], os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "behavior" && os.Args[2] == "refresh" {
		dir := os.Getenv("PHONE2_BEHAVIOR_DIR")
		if dir == "" {
			fmt.Fprintln(os.Stderr, "需要配置 PHONE2_BEHAVIOR_DIR")
			os.Exit(2)
		}
		if err := behavior.Refresh(context.Background(), dir, os.Getenv("PHONE2_PREDICT_URL")); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && (os.Args[1] == "action" || os.Args[1] == "trace") {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		err := experiment(ctx, os.Args[1:], os.Stdout)
		stop()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) >= 2 && (os.Args[1] == "interactions" || os.Args[1] == "watch" && len(os.Args) == 2) {
		local := os.Args[1] == "interactions"
		apps := os.Args[2:]
		if !local && os.Getenv("PHONE2_INTERACTION_APPS") != "" {
			apps = strings.Split(os.Getenv("PHONE2_INTERACTION_APPS"), ",")
		}
		observer, err := observe.New(apps, local)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		watch(ctx, observer, local)
		return
	}
	if len(os.Args) > 1 {
		if len(os.Args) != 4 || os.Args[1] != "compare" {
			fmt.Fprintln(os.Stderr, "用法: observe | observe watch | observe interactions <包名>... | observe compare <上一帧.json> <当前帧.json>")
			os.Exit(2)
		}
		before, err := observe.LoadControlTree(os.Args[2])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		after, err := observe.LoadControlTree(os.Args[3])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Printf("changed=%t\n", observe.PageChanged(before, after))
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	focus, err := observe.CurrentForeground(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("window=%s pid=%d bundle=%s\n", focus.WindowID, focus.PID, focus.Bundle)
}
