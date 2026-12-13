package main

import (
	"image"
	"strconv"
	"strings"
	"time"
)

// 手势坐标只在短时内存中用于命中测试，不进入事件、日志或请求。
type gesture struct {
	start, end int64
	from, to   image.Point
}

type interaction struct {
	Action string `json:"action"`
	Target string `json:"target"`
	Count  int    `json:"count"`
}

const (
	maxSequence  = 24                      // 每次停留最多保留末尾 24 组，连续同类操作合并
	maxLayoutAge = 1500 * time.Millisecond // 覆盖空闲期一轮采样，超时后不猜目标
	longPress    = 500 * time.Millisecond
)

func (a *visitActivity) appendInteraction(x interaction) {
	seq := a.Sequence
	if n := len(seq); n > 0 && seq[n-1].Action == x.Action && seq[n-1].Target == x.Target {
		seq[n-1].Count += x.Count
		return
	}
	if len(seq) == maxSequence {
		seq = seq[1:]
	}
	a.Sequence = append(seq, x)
}

// 只允许固定词表，不能把 compid、输入值或按键编号当成命中结果。
func targetLabel(bundle string, n layoutNode) string {
	if bundle == "com.huawei.hmos.calculator" {
		switch n.id {
		case "id_history_record_go":
			return "history_entry"
		case "id_history_back_icon":
			return "back"
		case "id_history_record_delete":
			return "delete_history"
		}
		if code, ok := strings.CutPrefix(n.id, "keyCode_"); ok {
			k, err := strconv.Atoi(code)
			switch {
			case err != nil:
				return "unknown"
			case k >= 0 && k <= 9:
				return "digit"
			case k >= 12 && k <= 15:
				return "operator"
			case k == 18:
				return "equals"
			default:
				return "auxiliary_key"
			}
		}
	}
	switch n.kind {
	case "List", "Grid", "Scroll", "Swiper", "ListItem", "GridItem", "Button", "TabBar", "Image", "Text", "TextInput", "TextArea", "RichEditor", "Search", "SearchField", "Toggle", "Checkbox", "Video", "Web":
		return strings.ToLower(n.kind)
	}
	if n.scroll {
		return "scroll_container"
	}
	return "control"
}

func (f layoutFrame) hit(p image.Point, swipe bool) string {
	target, depth := "unknown", -1
	for _, r := range f.regions {
		if r.depth < depth || !p.In(r.rect) || (swipe && !r.scroll) || (!swipe && !r.click) {
			continue
		}
		if depth == r.depth && target != r.target {
			target = "unknown"
			continue
		}
		target, depth = r.target, r.depth
	}
	return target
}

type layoutCache []layoutFrame

func (h *layoutCache) add(f layoutFrame) {
	const keep = 8
	if len(*h) == keep {
		*h = (*h)[1:]
	}
	*h = append(*h, f)
}

// 按按下时间选择当时已经读取完的树。抬起后新出现的按钮不能解释先前点击。
func (h layoutCache) classify(g gesture) (interaction, int64) {
	x := interaction{Action: "tap", Target: "unknown", Count: 1}
	if g.end-g.start >= longPress.Milliseconds() {
		x.Action = "long_press"
	}
	for i := len(h) - 1; i >= 0; i-- {
		f := h[i]
		age := g.start - f.at
		if age < 0 {
			continue
		}
		dx, dy := g.to.X-g.from.X, g.to.Y-g.from.Y
		// 以屏宽的 4% 作为抖动容差。边缘手势仅描述形状，不证明系统已执行导航。
		slop := max(1, f.screen.X*4/100)
		swipe := dx*dx+dy*dy >= slop*slop
		if swipe {
			switch {
			case g.from.Y >= f.screen.Y-f.screen.Y/25 && dy < -slop:
				x.Action, x.Target = "bottom_swipe_up", "system_edge"
				return x, age
			case g.from.X < slop && dx > slop || g.from.X >= f.screen.X-slop && dx < -slop:
				x.Action, x.Target = "side_swipe", "system_edge"
				return x, age
			case dx*dx > dy*dy:
				x.Action = "swipe_right"
				if dx < 0 {
					x.Action = "swipe_left"
				}
			case dy > 0:
				x.Action = "swipe_down"
			default:
				x.Action = "swipe_up"
			}
		}
		if age <= maxLayoutAge.Milliseconds() {
			x.Target = f.hit(g.from, swipe)
		}
		return x, age
	}
	return interaction{Action: "unknown", Target: "unknown", Count: 1}, -1
}
