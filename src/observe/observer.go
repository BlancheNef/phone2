package observe

import (
	"context"
	"fmt"
	"time"

	"github.com/BlancheNef/phone2/src/internal/record"
)

// 在同一个滚动容器中，用无障碍节点 ID 对齐前后两帧里的列表项。
// 位置仅在手机内存中比较，日志只输出移动或替换的项数。
type itemKey struct{ container, item string }
type itemPosition struct{ x, y int }

func visibleItems(root *ControlNode) map[itemKey]itemPosition {
	items := make(map[itemKey]itemPosition)
	var walk func(*ControlNode, string)
	walk = func(n *ControlNode, container string) {
		a := n.Attributes
		if a["visible"] == "false" {
			return
		}
		if a["scrollable"] == "true" && a["accessibilityId"] != "" {
			// 容器自身整体移位时，避免把它的子项错认成在容器内滚动。
			container = a["accessibilityId"] + ":" + a["bounds"]
		}
		if (a["type"] == "ListItem" || a["type"] == "GridItem") &&
			container != "" && a["accessibilityId"] != "" {
			var pos itemPosition
			if _, err := fmt.Sscanf(a["bounds"], "[%d,%d]", &pos.x, &pos.y); err == nil {
				items[itemKey{container, a["accessibilityId"]}] = pos
			}
		}
		for i := range n.Children {
			walk(&n.Children[i], container)
		}
	}
	walk(root, "")
	return items
}

type Observer struct {
	mode          *interactionMode
	focus         Foreground
	page          *ControlNode
	pending       *ControlNode
	items         map[itemKey]itemPosition
	events        []Event
	failedTreeFor Foreground
}

// 事件在本轮采样结束后交给汇总模块，避免组装请求占用控件树的采样期限。
type Event struct {
	Interaction Interaction
	Kind        string
	At          time.Time
	Focus       Foreground
	Tree        *ControlNode
}

func (o *Observer) record(kind string, focus Foreground, tree *ControlNode) {
	o.events = append(o.events, Event{Kind: kind, At: time.Now(), Focus: focus, Tree: tree})
}

func (o *Observer) UpdateFocus(f Foreground) {
	if f != o.focus {
		o.page, o.pending, o.items = nil, nil, nil
	}
	if f.Bundle != o.focus.Bundle {
		if o.focus.Bundle == "" {
			record.Report("foreground", "bundle=%s", f.Bundle)
			o.record("foreground", f, nil)
		} else {
			record.Report("app_changed", "from=%s to=%s", o.focus.Bundle, f.Bundle)
			o.record("app_changed", f, nil)
		}
	}
	o.focus = f
}

func (o *Observer) UpdatePage(tree *ControlNode) {
	o.observePage(tree, false)
}

func (o *Observer) observePage(tree *ControlNode, afterGesture bool) {
	summary := summarizePage(tree)
	if summary.path == "" && len(summary.containers) == 0 && tree.Attributes["type"] != "root" {
		o.record("page_unavailable", o.focus, nil)
		return // 采样证据不足，保留上一份有效基准。
	}
	items := visibleItems(tree)
	switch {
	case o.page == nil:
		record.Report("baseline", "bundle=%s window=%s path=%s items=%d", o.focus.Bundle, o.focus.WindowID, summary.path, len(items))
		o.record("baseline", o.focus, tree)
	case PageChanged(o.page, tree):
		// 新版在手势与结构变化同时出现时立即确认，其余情况仍要求连续两帧。
		if !afterGesture && (o.pending == nil || PageChanged(o.pending, tree)) {
			o.pending = tree
			return
		}
		record.Report("page_changed", "bundle=%s window=%s path=%s", o.focus.Bundle, o.focus.WindowID, summary.path)
		o.record("page_changed", o.focus, tree)
	default:
		moved, added := 0, 0
		for key, pos := range items {
			old, ok := o.items[key]
			if !ok {
				added++
			} else if old != pos {
				moved++
			}
		}
		removed := len(o.items) + added - len(items)
		if moved > 0 {
			record.Report("same_page_list_moved", "bundle=%s moved=%d", o.focus.Bundle, moved)
			o.record("same_page_list_moved", o.focus, nil)
		} else if added+removed > 0 {
			record.Report("same_page_items_changed", "bundle=%s added=%d removed=%d", o.focus.Bundle, added, removed)
			o.record("same_page_items_changed", o.focus, nil)
		}
	}
	o.page, o.pending, o.items = tree, nil, items
}

// An instrumented build may consume the same foreground-checked sample as watch.
// Production leaves this nil and writes no UI selector files.
var inspectSample func(Foreground, *ControlNode)

func (o *Observer) sample(ctx context.Context) error {
	f, err := CurrentForeground(ctx)
	if err != nil {
		return err
	}
	o.UpdateFocus(f)
	return o.sampleLayout(ctx, f)
}

func (o *Observer) sampleLayout(ctx context.Context, f Foreground) error {
	// 上一轮没拿到可用树。再次读到同一焦点后，允许用包名完成待发的切换摘要。
	retrying := o.failedTreeFor == f
	tree, err := ReadControlTree(ctx, f.WindowID)
	if err != nil {
		o.failedTreeFor = f
		if retrying {
			o.record("page_unavailable", f, nil)
		}
		return err
	}
	// 导出控件树期间也可能切换 App。焦点变了就丢弃这份树。
	latest, err := CurrentForeground(ctx)
	if err != nil {
		o.failedTreeFor = f
		if retrying {
			o.record("page_unavailable", f, nil)
		}
		return err
	}
	o.failedTreeFor = Foreground{}
	if latest != f {
		o.UpdateFocus(latest)
		return nil
	}
	o.UpdatePage(tree)
	if inspectSample != nil {
		inspectSample(f, tree)
	}
	return nil
}

// New enables real touch association only for explicitly selected applications.
func New(apps []string, local bool) (*Observer, error) {
	mode, err := newInteractionMode(apps, local)
	if err != nil {
		return nil, err
	}
	return &Observer{mode: mode}, nil
}

func (o *Observer) Close() {
	if o.mode != nil {
		o.mode.reset()
	}
}

// TakeEvents transfers ownership to the consumer, including on a failed sample.
func (o *Observer) TakeEvents() []Event {
	events := o.events
	o.events = nil
	return events
}

func (o *Observer) Sample(ctx context.Context) ([]Event, error) {
	var err error
	if o.mode == nil {
		err = o.sample(ctx)
	} else {
		err = o.mode.sample(ctx, o)
	}
	return o.TakeEvents(), err
}

func (o *Observer) Bundle() string { return o.focus.Bundle }

const SampleInterval = time.Second

func (o *Observer) Wait(ctx context.Context, start time.Time) {
	var wake <-chan struct{}
	delay := SampleInterval
	if o.mode != nil {
		wake = o.mode.wake
		if time.Now().Before(o.mode.activeUntil) {
			delay = 200 * time.Millisecond
		}
	}
	select {
	case <-ctx.Done():
	case <-wake:
	case <-time.After(delay - time.Since(start)):
	}
}
