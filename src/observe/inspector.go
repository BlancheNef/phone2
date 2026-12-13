package observe

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"math"
	"os/exec"
	"strconv"
	"strings"
)

const (
	maxLayoutNodes = 20000
	maxLayoutDepth = 256
)

var errPrivateWindow = errors.New("跳过隐私窗口")
var errBadLayout = errors.New("inspector 结构不完整或与前台不符")

// 只解析结构字段。childSize 表示直接子节点数，不能靠缩进空格数量推断可见性。
type layoutNode struct {
	kind, id, aid          string
	children               int
	visible, click, scroll bool
	box                    [4]float64
	geometry               uint8
}

type hitRegion struct {
	rect          image.Rectangle
	target        string
	click, scroll bool
	depth         int
}

type layoutFrame struct {
	at      int64 // 手机墙钟毫秒，和 evdev 时间戳对齐
	screen  image.Point
	regions []hitRegion
}

func readInspector(ctx context.Context, focus Foreground, size image.Point) (*ControlNode, layoutFrame, error) {
	cmd := exec.CommandContext(ctx, "/bin/hidumper", "-s", "WindowManagerService", "-a", "-w "+focus.WindowID+" -inspector")
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, layoutFrame{}, err
	}
	if err = cmd.Start(); err != nil {
		return nil, layoutFrame{}, err
	}
	root, frame, err := parseInspector(pipe, focus, size)
	if err != nil {
		pipe.Close()
	}
	wait := cmd.Wait()
	if err != nil {
		return nil, layoutFrame{}, err
	}
	if wait != nil {
		return nil, layoutFrame{}, wait
	}
	return root, frame, nil
}

func parseInspector(r io.Reader, f Foreground, size image.Point) (*ControlNode, layoutFrame, error) {
	var nodes []layoutNode
	var windowOK, appOK, public bool
	var cur *layoutNode
	scan := bufio.NewScanner(r)
	scan.Buffer(make([]byte, 8192), 1<<20)
	for scan.Scan() {
		s := strings.TrimSpace(scan.Text())
		if name, count, ok := strings.Cut(s, " childSize:"); ok && strings.HasPrefix(name, "|-> ") {
			if cur != nil || len(nodes) >= maxLayoutNodes {
				return nil, layoutFrame{}, errBadLayout
			}
			n, err := strconv.Atoi(strings.TrimSpace(count))
			if err != nil || n < 0 || n > maxLayoutNodes {
				return nil, layoutFrame{}, errBadLayout
			}
			nodes = append(nodes, layoutNode{kind: strings.TrimSpace(name[4:]), children: n})
			cur = &nodes[len(nodes)-1]
			continue
		}
		key, value, ok := strings.Cut(strings.TrimPrefix(s, "| "), ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		if len(nodes) == 0 {
			switch key {
			case "WinId":
				windowOK = value == f.WindowID
			case "bundleName":
				appOK = value == f.Bundle
			case "isPrivacyMode":
				if value != "false" {
					return nil, layoutFrame{}, errPrivateWindow
				}
				public = true
			}
			continue
		}
		if cur == nil {
			continue
		}
		switch key {
		case "ID":
			cur.aid = value
		case "compid":
			if landmark.MatchString(value) {
				cur.id = value
			}
		case "visible":
			cur.visible = value == "1"
		case "clickable":
			cur.click = value == "1"
		case "scrollable":
			cur.scroll = value == "1"
		case "left", "top", "width", "height":
			i := map[string]int{"left": 0, "top": 1, "width": 2, "height": 3}[key]
			v, err := strconv.ParseFloat(value, 64)
			if err != nil || math.IsNaN(v) || math.Abs(v) > 1e8 {
				return nil, layoutFrame{}, errBadLayout
			}
			cur.box[i] = v
			cur.geometry |= 1 << i
		case "childTree":
			if cur.geometry != 15 {
				return nil, layoutFrame{}, errBadLayout
			}
			cur = nil
		}
	}
	if !public {
		return nil, layoutFrame{}, errPrivateWindow
	}
	if scan.Err() != nil || cur != nil || !windowOK || !appOK || len(nodes) == 0 {
		return nil, layoutFrame{}, errBadLayout
	}
	// 切页动画有时把两页都标为可见。只在存在另一张对齐屏幕的整页时，
	// 才丢弃水平移出中的整页，保留常规的小面板和列表。
	fullPage := func(n layoutNode) bool {
		return n.visible && (n.kind == "NavBar" || n.kind == "NavDestination") &&
			int(math.Round(n.box[2])) == size.X && int(math.Round(n.box[3])) == size.Y && math.Round(n.box[1]) == 0
	}
	for _, n := range nodes {
		if fullPage(n) && math.Round(n.box[0]) == 0 {
			for i, p := range nodes {
				if fullPage(p) && math.Round(p.box[0]) != 0 {
					nodes[i].visible = false
				}
			}
			break
		}
	}
	frame := layoutFrame{screen: size}
	index := 0
	var visit func(image.Rectangle, int) (ControlNode, error)
	visit = func(clip image.Rectangle, depth int) (ControlNode, error) {
		if index >= len(nodes) || depth > maxLayoutDepth {
			return ControlNode{}, errBadLayout
		}
		n := nodes[index]
		index++
		x, y := n.box[0], n.box[1]
		bounds := image.Rectangle{Min: image.Pt(int(math.Round(x)), int(math.Round(y))), Max: image.Pt(int(math.Round(x+n.box[2])), int(math.Round(y+n.box[3])))}
		bounds = bounds.Intersect(clip)
		if !n.visible {
			bounds = image.Rectangle{}
		}
		var node ControlNode
		if !bounds.Empty() {
			label := targetLabel(f.Bundle, n)
			// 点击只向外提供类别。键帽编号不进入页面 ID 集合。
			id := n.id
			if strings.HasPrefix(id, "keyCode_") {
				id = ""
			}
			node.Attributes = map[string]string{"visible": "true", "type": n.kind, "id": id, "accessibilityId": n.aid,
				"bounds":    fmt.Sprintf("[%d,%d][%d,%d]", bounds.Min.X, bounds.Min.Y, bounds.Max.X, bounds.Max.Y),
				"clickable": strconv.FormatBool(n.click), "scrollable": strconv.FormatBool(n.scroll)}
			if n.click || n.scroll {
				frame.regions = append(frame.regions, hitRegion{bounds, label, n.click, n.scroll, depth})
			}
		}
		for j := 0; j < n.children; j++ {
			child, err := visit(bounds, depth+1)
			if err != nil {
				return ControlNode{}, err
			}
			if child.Attributes != nil {
				node.Children = append(node.Children, child)
			}
		}
		return node, nil
	}
	root, err := visit(image.Rectangle{Max: size}, 0)
	if err != nil || index != len(nodes) || root.Attributes == nil {
		return nil, layoutFrame{}, errBadLayout
	}
	return &root, frame, nil
}
