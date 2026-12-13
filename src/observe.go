package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type Foreground struct {
	WindowID string
	PID      int
	Bundle   string
}

var bundleName = regexp.MustCompile(`^[A-Za-z0-9_]+(\.[A-Za-z0-9_]+)+$`)

func currentForeground(ctx context.Context) (Foreground, error) {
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

// ControlNode 对应 dumpLayout 中的一个节点。Children 保留直接子节点及其顺序。
type ControlNode struct {
	Attributes map[string]string `json:"attributes"`
	Children   []ControlNode     `json:"children"`
}

func (n *ControlNode) removeTextFields() {
	delete(n.Attributes, "text")
	delete(n.Attributes, "hint")
	delete(n.Attributes, "originalText")
	delete(n.Attributes, "accessibilityText")
	delete(n.Attributes, "description")
	for i := range n.Children {
		n.Children[i].removeTextFields()
	}
}

// readControlTree 读取指定窗口的一次布局快照，返回过滤后的根节点。
func readControlTree(ctx context.Context, windowID string) (*ControlNode, error) {
	if _, err := strconv.ParseUint(windowID, 10, 64); err != nil {
		return nil, fmt.Errorf("无效的窗口 ID %q", windowID)
	}

	// uitest 将原始 JSON 写到文件。每次使用独立的私有目录，读取后清理。
	dir, err := os.MkdirTemp("/data/local/tmp", "phone2-layout-")
	if err != nil {
		return nil, fmt.Errorf("创建布局临时目录: %w", err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "layout.json")
	cmd := exec.CommandContext(ctx, "/bin/uitest", "dumpLayout", "-w", windowID, "-p", path)
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("导出窗口 %s 的控件树: %w", windowID, err)
	}
	return loadControlTree(path)
}

func loadControlTree(path string) (*ControlNode, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取布局文件: %w", err)
	}
	var root ControlNode
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, fmt.Errorf("解析控件树: %w", err)
	}
	if root.Attributes == nil {
		return nil, fmt.Errorf("布局缺少根节点属性")
	}
	root.removeTextFields()
	return &root, nil
}

type pageSummary struct {
	path       string
	containers map[string]bool
}

func summarizePage(root *ControlNode) pageSummary {
	summary := pageSummary{containers: make(map[string]bool)}
	var walk func(*ControlNode, string)
	walk = func(n *ControlNode, parent string) {
		a := n.Attributes
		if a["visible"] == "false" {
			return
		}
		if summary.path == "" {
			summary.path = a["pagePath"]
		}
		switch a["type"] {
		case "ListItem", "GridItem":
			return // 滚动会替换条目；条目内部的布局不参与页面比较。
		case "NavBar", "NavDestination", "Tabs", "Web":
			// 仅保留这些容器的嵌套路径，同一路径出现多次只记一次。
			parent += "/" + a["type"]
			summary.containers[parent] = true
		}
		for i := range n.Children {
			walk(&n.Children[i], parent)
		}
	}
	walk(root, "")
	return summary
}

// pageChanged 比较同一应用的两次采样。false 表示没有足够证据判为换页。
func pageChanged(previous, current *ControlNode) bool {
	if previous == nil || current == nil {
		return false
	}
	before, after := summarizePage(previous), summarizePage(current)
	if before.path != "" && after.path != "" && before.path != after.path {
		return true
	}
	return len(before.containers) > 0 && len(after.containers) > 0 &&
		!maps.Equal(before.containers, after.containers)
}

func main() {
	if len(os.Args) == 4 && os.Args[1] == "predict" && os.Args[2] == "replay" {
		if err := replayPrediction(context.Background(), os.Args[3], os.Stdout); err != nil {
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
		if err := refreshRules(context.Background(), dir, os.Getenv("PHONE2_PREDICT_URL")); err != nil {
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
		mode, err := newInteractionMode(apps, local)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		watch(ctx, mode)
		return
	}
	if len(os.Args) > 1 {
		if len(os.Args) != 4 || os.Args[1] != "compare" {
			fmt.Fprintln(os.Stderr, "用法: observe | observe watch | observe interactions <包名>... | observe compare <上一帧.json> <当前帧.json>")
			os.Exit(2)
		}
		before, err := loadControlTree(os.Args[2])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		after, err := loadControlTree(os.Args[3])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Printf("changed=%t\n", pageChanged(before, after))
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	focus, err := currentForeground(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("window=%s pid=%d bundle=%s\n", focus.WindowID, focus.PID, focus.Bundle)
}
