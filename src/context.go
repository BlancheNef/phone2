package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type pageClues struct {
	Structure         *visibleStructure `json:"structure,omitempty"`
	Path              string            `json:"path,omitempty"`
	Containers        []string          `json:"containers,omitempty"`
	VisibleControlIDs []string          `json:"visible_control_ids,omitempty"`
}

// 仅匹配 ID 开头的 URL 形式，保留 PageFrame#UntitledPage 等组件名。
var urlControlID = regexp.MustCompile(`(?i)^([a-z][a-z0-9+.-]*://|//|data:|blob:|mailto:|tel:)`)

func describePage(tree *ControlNode) pageClues {
	summary := summarizePage(tree)
	ids := make(map[string]bool)
	structure := visibleStructure{Types: map[string]int{}}
	var walk func(*ControlNode)
	walk = func(node *ControlNode) {
		if node.Attributes["visible"] == "false" {
			return
		}
		structure.count(node.Attributes)
		if id := strings.TrimSpace(node.Attributes["id"]); id != "" && !urlControlID.MatchString(id) {
			ids[id] = true
		}
		for i := range node.Children {
			walk(&node.Children[i])
		}
	}
	walk(tree)
	return pageClues{Structure: &structure, Path: summary.path, Containers: slices.Sorted(maps.Keys(summary.containers)), VisibleControlIDs: slices.Sorted(maps.Keys(ids))}
}

type visitLocation struct {
	ID     uint64     `json:"visit_id"`
	Bundle string     `json:"bundle"`
	Page   *pageClues `json:"page,omitempty"`
}

type visitActivity struct {
	Sequence      []interaction `json:"interaction_sequence,omitempty"`
	SampleErrors  *int          `json:"sample_errors,omitempty"`
	MovedFrames   int           `json:"list_moved_frames"`
	ChangedFrames int           `json:"items_changed_frames"`
}

type pageVisit struct {
	visitLocation
	EnteredBy  string        `json:"entered_by"`
	DurationMS int64         `json:"observed_duration_ms"`
	Activity   visitActivity `json:"activity"`
	LeftBy     string        `json:"left_by"`
}

type transitionEvent struct {
	Type string `json:"type"`
	From uint64 `json:"from_visit_id"`
	To   uint64 `json:"to_visit_id"`
}

type memorySnapshot struct {
	TotalMiB     int64          `json:"total_mib"`
	AvailableMiB int64          `json:"available_mib"`
	AvailablePct float64        `json:"available_pct"`
	Reclaim      *reclaimWindow `json:"reclaim,omitempty"`
}

type resourceDecision struct {
	ForVisit uint64 `json:"for_visit_id"`
	Action   string `json:"action"`
	Target   string `json:"target"`
	Status   string `json:"execution_status"`
}

type predictionRequest struct {
	FeedbackWindowMS int64               `json:"feedback_window_ms,omitempty"`
	Feedback         *predictionFeedback `json:"prediction_feedback,omitempty"`
	Earlier          []earlierVisit      `json:"earlier_visits,omitempty"`
	BehaviorRules    []json.RawMessage   `json:"behavior_rules,omitempty"`
	Version          int                 `json:"schema_version"`
	Event            transitionEvent     `json:"event"`
	Trajectory       []pageVisit         `json:"trajectory"`
	Current          visitLocation       `json:"current"`
	Recent           []string            `json:"recently_visible"`
	Installed        []string            `json:"installed"`
	Memory           memorySnapshot      `json:"memory"`
	LastDecision     *resourceDecision   `json:"last_decision,omitempty"`
}

const recentVisitLimit = 12

type contextSummary struct {
	past    visitIndex
	started time.Time
	visit   pageVisit
	recent  []string
	history []pageVisit
	pending bool
}

func (s *contextSummary) accept(e observationEvent) *predictionRequest {
	switch e.kind {
	case "interaction":
		if e.focus.Bundle == s.visit.Bundle {
			s.visit.Activity.appendInteraction(e.interaction)
		}
	case "same_page_list_moved":
		s.visit.Activity.MovedFrames++
	case "same_page_items_changed":
		s.visit.Activity.ChangedFrames++
	case "foreground", "app_changed", "page_changed":
		entry := e.kind
		if e.kind == "foreground" {
			entry = "observation_started"
		} else {
			s.visit.DurationMS = e.at.Sub(s.started).Milliseconds()
			s.visit.LeftBy = e.kind
			var preceding string
			if n := len(s.history); n > 0 {
				preceding = s.history[n-1].Bundle
			}
			s.past.add(s.visit, preceding, e.at)
			s.history = append(s.history, s.visit)
			if len(s.history) > recentVisitLimit {
				s.history = s.history[1:]
			}
			s.pending = true
		}
		s.visit = pageVisit{visitLocation: visitLocation{ID: s.visit.ID + 1, Bundle: e.focus.Bundle}, EnteredBy: entry}
		s.visit.Activity.SampleErrors = new(int)
		s.started = e.at
		if e.kind != "page_changed" {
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
		if e.tree != nil {
			clues := describePage(e.tree)
			s.visit.Page = &clues
		}
		if s.pending {
			s.pending = false
			last := s.history[len(s.history)-1]
			return &predictionRequest{
				Earlier: s.past.selectFor(s.history[0].ID, s.visit.Bundle, last.Bundle, e.at),
				Version: 2, Event: transitionEvent{Type: last.LeftBy, From: last.ID, To: s.visit.ID},
				Current: s.visit.visitLocation, Trajectory: slices.Clone(s.history), Recent: slices.Clone(s.recent),
			}
		}
	}
	return nil
}

func parseMemory(data string) (memorySnapshot, error) {
	var total, available int64 = -1, -1
	for line := range strings.Lines(data) {
		fields := strings.Fields(line)
		if len(fields) == 0 || (fields[0] != "MemTotal:" && fields[0] != "MemAvailable:") {
			continue
		}
		if len(fields) != 3 || fields[2] != "kB" {
			return memorySnapshot{}, fmt.Errorf("无效的内存字段 %q", line)
		}
		value, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			return memorySnapshot{}, err
		}
		if fields[0] == "MemTotal:" {
			total = value
		} else {
			available = value
		}
	}
	if total <= 0 || available < 0 || available > total {
		return memorySnapshot{}, fmt.Errorf("无效的内存快照: MemTotal=%d MemAvailable=%d", total, available)
	}
	return memorySnapshot{TotalMiB: total / 1024, AvailableMiB: available / 1024,
		AvailablePct: math.Round(1000*float64(available)/float64(total)) / 10}, nil
}

func buildPrediction(ctx context.Context, request predictionRequest) ([]byte, error) {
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
	meminfo, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return nil, err
	}
	capacity, err := parseMemory(string(meminfo))
	if err != nil {
		return nil, err
	}
	capacity.Reclaim = request.Memory.Reclaim
	request.Memory = capacity
	request.Installed = slices.Compact(installed)
	if rules, err := loadMatchingRules(os.Getenv("PHONE2_BEHAVIOR_DIR"), request); err == nil {
		request.BehaviorRules = rules
	} else {
		report("behavior_error", "%v", err)
	}
	return request.encode()
}

func (r predictionRequest) encode() ([]byte, error) {
	// 达到 cloud2 的请求上限时，从最早的已结束停留开始裁剪。
	for {
		data, err := json.Marshal(r)
		if err != nil {
			return nil, err
		}
		if len(data) <= 128*1024 {
			return data, nil
		}
		if len(r.Earlier) > 0 {
			r.Earlier = r.Earlier[1:]
			continue
		}
		if len(r.Trajectory) <= 1 {
			if r.Feedback != nil {
				r.Feedback = nil
				continue
			}
			return nil, fmt.Errorf("预测 JSON 超过 128 KiB (%d bytes)", len(data))
		}
		r.Trajectory = r.Trajectory[1:]
		if r.Feedback != nil && r.Feedback.ForVisit < r.Trajectory[0].ID {
			r.Feedback = nil
		}
	}
}
