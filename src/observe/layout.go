package observe

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
)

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

// ReadControlTree 读取指定窗口的一次布局快照，返回过滤后的根节点。
func ReadControlTree(ctx context.Context, windowID string) (*ControlNode, error) {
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
	return LoadControlTree(path)
}

func LoadControlTree(path string) (*ControlNode, error) {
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

// PageChanged 比较同一应用的两次采样。false 表示没有足够证据判为换页。
func PageChanged(previous, current *ControlNode) bool {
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
