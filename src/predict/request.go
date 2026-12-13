package predict

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/BlancheNef/phone2/src/behavior"
	"github.com/BlancheNef/phone2/src/internal/record"
	"github.com/BlancheNef/phone2/src/observe"
	"github.com/BlancheNef/phone2/src/resource"
	"github.com/BlancheNef/phone2/src/trajectory"
)

type resourceDecision struct {
	ForVisit uint64 `json:"for_visit_id"`
	Action   string `json:"action"`
	Target   string `json:"target"`
	Status   string `json:"execution_status"`
}

type Request struct {
	trajectory.Snapshot
	FeedbackWindowMS int64               `json:"feedback_window_ms,omitempty"`
	Feedback         *predictionFeedback `json:"prediction_feedback,omitempty"`

	BehaviorRules []json.RawMessage `json:"behavior_rules,omitempty"`
	Version       int               `json:"schema_version"`

	Installed      []string          `json:"installed"`
	KillCandidates []string          `json:"kill_candidates,omitempty"`
	Memory         resource.Memory   `json:"memory"`
	LastDecision   *resourceDecision `json:"last_decision,omitempty"`
}

func Build(ctx context.Context, request Request) ([]byte, error) {
	// 只在实际要打印请求时读取资源状态，使用独立于控件树采样的期限。
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/bin/bm", "dump", "-a").Output()
	if err != nil {
		return nil, fmt.Errorf("读取已安装应用: %w", err)
	}
	var installed []string
	for _, line := range strings.Split(string(out), "\n") {
		if name := strings.TrimSpace(line); observe.ValidBundle(name) {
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
	capacity, err := resource.ParseMemory(string(meminfo))
	if err != nil {
		return nil, err
	}
	capacity.Reclaim = request.Memory.Reclaim
	request.Memory = capacity
	request.Installed = slices.Compact(installed)
	request.KillCandidates = killCandidates(request.Current.Bundle, request.Recent, request.Installed, request.Memory)
	if rules, err := behavior.MatchingRules(os.Getenv("PHONE2_BEHAVIOR_DIR"), request.Snapshot); err == nil {
		request.BehaviorRules = rules
	} else {
		record.Report("behavior_error", "%v", err)
	}
	return request.Encode()
}

// 只声明可供模型评估的包名。近期可见不证明进程仍然存活。
// 没有直接回收扫描时，不请求停止建议。手动 action 命令与此列表无关。
func killCandidates(foreground string, recent, installed []string, memory resource.Memory) []string {
	if memory.Reclaim == nil || memory.Reclaim.WindowMS <= 0 || memory.Reclaim.DirectScan == 0 {
		return nil
	}
	var candidates []string
	for _, app := range recent {
		name := strings.ToLower(app)
		if app == foreground || !observe.ValidBundle(app) || strings.HasPrefix(name, "com.ohos.") ||
			strings.Contains(name, "inputmethod") || name == "com.huawei.hmos.settings" ||
			name == "com.huawei.hmos.systemui" {
			continue
		}
		if slices.Contains(installed, app) && !slices.Contains(candidates, app) {
			candidates = append(candidates, app)
		}
	}
	return candidates
}

func allowedKills(foreground string, recent, installed []string, memory resource.Memory, sent []string) []string {
	if len(sent) == 0 {
		return nil
	}
	candidates := killCandidates(foreground, recent, installed, memory)
	return slices.DeleteFunc(candidates, func(app string) bool { return !slices.Contains(sent, app) })
}

func (r Request) Encode() ([]byte, error) {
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

func NewRequest(s trajectory.Snapshot) Request { return Request{Snapshot: s, Version: 2} }
