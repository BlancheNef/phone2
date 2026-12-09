package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"
)

type pageClues struct {
	Path              string   `json:"path,omitempty"`
	Containers        []string `json:"containers,omitempty"`
	VisibleControlIDs []string `json:"visible_control_ids,omitempty"`
}

// 仅匹配 ID 开头的 URL 形式，保留 PageFrame#UntitledPage 等组件名。
var urlControlID = regexp.MustCompile(`(?i)^([a-z][a-z0-9+.-]*://|//|data:|blob:|mailto:|tel:)`)

func describePage(tree *ControlNode) pageClues {
	summary := summarizePage(tree)
	ids := make(map[string]bool)
	var walk func(*ControlNode)
	walk = func(node *ControlNode) {
		if node.Attributes["visible"] == "false" {
			return
		}
		if id := strings.TrimSpace(node.Attributes["id"]); id != "" && !urlControlID.MatchString(id) {
			ids[id] = true
		}
		for i := range node.Children {
			walk(&node.Children[i])
		}
	}
	walk(tree)
	return pageClues{Path: summary.path, Containers: slices.Sorted(maps.Keys(summary.containers)), VisibleControlIDs: slices.Sorted(maps.Keys(ids))}
}

type pageVisit struct {
	pageClues
	Bundle        string `json:"bundle"`
	DurationMS    int64  `json:"observed_duration_ms"`
	MovedFrames   int    `json:"list_moved_frames"`
	ChangedFrames int    `json:"items_changed_frames"`
}

type pageTransition struct {
	Trigger  string     `json:"trigger"`
	Previous pageVisit  `json:"previous"`
	Current  *pageClues `json:"current,omitempty"`
}

type contextSummary struct {
	started time.Time
	visit   pageVisit
	recent  []string
	pending *pageTransition // 已观测到切 App，等待新焦点的页面信息。
}

func (s *contextSummary) accept(e observationEvent) *pageTransition {
	switch e.kind {
	case "same_page_list_moved":
		s.visit.MovedFrames++
	case "same_page_items_changed":
		s.visit.ChangedFrames++
	case "foreground", "app_changed", "page_changed":
		if e.kind != "foreground" {
			s.visit.DurationMS = e.at.Sub(s.started).Milliseconds()
			s.pending = &pageTransition{Trigger: e.kind, Previous: s.visit}
		}
		s.visit = pageVisit{Bundle: e.focus.Bundle}
		s.started = e.at
		if e.kind != "page_changed" {
			// 沿用手机端已有的 12 个近期应用窗口，最近出现的包排在末尾。
			const recentAppLimit = 12
			s.recent = slices.DeleteFunc(s.recent, func(app string) bool { return app == e.focus.Bundle })
			s.recent = append(s.recent, e.focus.Bundle)
			if len(s.recent) > recentAppLimit {
				s.recent = s.recent[1:]
			}
			return nil
		}
		fallthrough
	case "baseline", "page_unavailable":
		transition := s.pending
		s.pending = nil
		if e.tree != nil {
			clues := describePage(e.tree)
			s.visit.pageClues = clues
			if transition != nil {
				transition.Current = &clues
			}
		}
		return transition
	}
	return nil
}

func availableMemoryMiB() (int, error) {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, err
	}
	for line := range strings.Lines(string(data)) {
		if value, ok := strings.CutPrefix(line, "MemAvailable:"); ok {
			var kib int
			if _, err := fmt.Sscanf(value, "%d kB", &kib); err != nil {
				return 0, err
			}
			return kib / 1024, nil
		}
	}
	return 0, fmt.Errorf("未读到 MemAvailable")
}

func buildPrediction(ctx context.Context, foreground string, recent []string, page *pageTransition) ([]byte, error) {
	// 只在实际要打印请求时读取资源状态，使用独立于控件树采样的期限。
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/bin/bm", "dump", "-a").Output()
	if err != nil {
		return nil, fmt.Errorf("读取已安装应用: %w", err)
	}
	var installed []string
	for _, line := range strings.Split(string(out), "\n") {
		if name := strings.TrimSpace(line); bundleName.MatchString(name) {
			installed = append(installed, name)
		}
	}
	if len(installed) == 0 {
		return nil, fmt.Errorf("未读到已安装应用")
	}
	slices.Sort(installed)
	memory, err := availableMemoryMiB()
	if err != nil {
		return nil, err
	}
	body := map[string]any{
		"foreground": foreground, "recently_visible": recent, "page": page,
		"available_memory_mib": memory, "installed": slices.Compact(installed),
	}
	data, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	// 与 cloud2 的 MAX_BODY_BYTES 对齐，避免把超出服务端上限的数据标成可发送。
	if len(data) > 128*1024 {
		return nil, fmt.Errorf("预测 JSON 超过 128 KiB (%d bytes)", len(data))
	}
	return data, nil
}
