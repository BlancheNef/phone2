package main

import (
	"context"
	"fmt"
	"os"
	"time"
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

type liveObserver struct {
	focus         Foreground
	page          *ControlNode
	pending       *ControlNode
	items         map[itemKey]itemPosition
	events        []observationEvent
	failedTreeFor Foreground
}

// 事件在本轮采样结束后交给汇总模块，避免组装请求占用控件树的采样期限。
type observationEvent struct {
	interaction interaction
	kind        string
	at          time.Time
	focus       Foreground
	tree        *ControlNode
}

func (o *liveObserver) record(kind string, focus Foreground, tree *ControlNode) {
	o.events = append(o.events, observationEvent{kind: kind, at: time.Now(), focus: focus, tree: tree})
}

func report(event, format string, args ...any) {
	fmt.Printf("%s %s %s\n", time.Now().Format("15:04:05.000"), event, fmt.Sprintf(format, args...))
}

func (o *liveObserver) updateFocus(f Foreground) {
	if f != o.focus {
		o.page, o.pending, o.items = nil, nil, nil
	}
	if f.Bundle != o.focus.Bundle {
		if o.focus.Bundle == "" {
			report("foreground", "bundle=%s", f.Bundle)
			o.record("foreground", f, nil)
		} else {
			report("app_changed", "from=%s to=%s", o.focus.Bundle, f.Bundle)
			o.record("app_changed", f, nil)
		}
	}
	o.focus = f
}

func (o *liveObserver) updatePage(tree *ControlNode) {
	o.observePage(tree, false)
}

func (o *liveObserver) observePage(tree *ControlNode, afterGesture bool) {
	summary := summarizePage(tree)
	if summary.path == "" && len(summary.containers) == 0 && tree.Attributes["type"] != "root" {
		o.record("page_unavailable", o.focus, nil)
		return // 采样证据不足，保留上一份有效基准。
	}
	items := visibleItems(tree)
	switch {
	case o.page == nil:
		report("baseline", "bundle=%s window=%s path=%s items=%d", o.focus.Bundle, o.focus.WindowID, summary.path, len(items))
		o.record("baseline", o.focus, tree)
	case pageChanged(o.page, tree):
		// 新版在手势与结构变化同时出现时立即确认，其余情况仍要求连续两帧。
		if !afterGesture && (o.pending == nil || pageChanged(o.pending, tree)) {
			o.pending = tree
			return
		}
		report("page_changed", "bundle=%s window=%s path=%s", o.focus.Bundle, o.focus.WindowID, summary.path)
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
			report("same_page_list_moved", "bundle=%s moved=%d", o.focus.Bundle, moved)
			o.record("same_page_list_moved", o.focus, nil)
		} else if added+removed > 0 {
			report("same_page_items_changed", "bundle=%s added=%d removed=%d", o.focus.Bundle, added, removed)
			o.record("same_page_items_changed", o.focus, nil)
		}
	}
	o.page, o.pending, o.items = tree, nil, items
}

// An instrumented build may consume the same foreground-checked sample as watch.
// Production leaves this nil and writes no UI selector files.
var inspectSample func(Foreground, *ControlNode)

func (o *liveObserver) sample(ctx context.Context) error {
	f, err := currentForeground(ctx)
	if err != nil {
		return err
	}
	o.updateFocus(f)
	return o.sampleLayout(ctx, f)
}

func (o *liveObserver) sampleLayout(ctx context.Context, f Foreground) error {
	// 上一轮没拿到可用树。再次读到同一焦点后，允许用包名完成待发的切换摘要。
	retrying := o.failedTreeFor == f
	tree, err := readControlTree(ctx, f.WindowID)
	if err != nil {
		o.failedTreeFor = f
		if retrying {
			o.record("page_unavailable", f, nil)
		}
		return err
	}
	// 导出控件树期间也可能切换 App。焦点变了就丢弃这份树。
	latest, err := currentForeground(ctx)
	if err != nil {
		o.failedTreeFor = f
		if retrying {
			o.record("page_unavailable", f, nil)
		}
		return err
	}
	o.failedTreeFor = Foreground{}
	if latest != f {
		o.updateFocus(latest)
		return nil
	}
	o.updatePage(tree)
	if inspectSample != nil {
		inspectSample(f, tree)
	}
	return nil
}

// Focus can change during dumpLayout. Its new tree may arrive one sample later.
type switchEvidence struct {
	lastFocus string
	confirmed bool
}

func (e *switchEvidence) see(event observationEvent, priorBundle string) {
	if event.kind == "app_changed" {
		e.confirmed = priorBundle != "" && e.lastFocus == priorBundle
	}
}

func watch(ctx context.Context, mode *interactionMode) {
	var observer liveObserver
	var summary contextSummary
	var reclaim reclaimSampler
	local := mode != nil && mode.local
	var wake <-chan struct{}
	if mode != nil {
		defer mode.reset()
		wake = mode.wake
		if local {
			defer func() { mode.preview(summary.visit) }()
		}
	}
	sender := newPredictionSender(os.Getenv("PHONE2_PREDICT_URL"))
	type journalEntry struct {
		p     predictionRequest
		at    time.Time
		split bool
	}
	var updates chan journalEntry
	split := true
	if dir := os.Getenv("PHONE2_BEHAVIOR_DIR"); dir != "" && !local {
		journal, err := openJournal(dir)
		if err != nil {
			report("behavior_error", "%v", err)
		} else {
			updates = make(chan journalEntry, 16)
			done := make(chan struct{})
			go func() {
				defer close(done)
				for entry := range updates {
					if entry.split {
						journal.newSession = true
					}
					if err := journal.record(entry.p, entry.at); err != nil {
						report("behavior_error", "%v", err)
						continue
					}
					journal.maybeRefresh(ctx, sender.url)
				}
			}()
			defer func() { close(updates); <-done }()
		}
	}
	defer sender.pending.Wait()
	const sampleInterval = time.Second
	const sampleTimeout = 5 * time.Second
	var previousEnd int64
	var evidence switchEvidence
	for ctx.Err() == nil {
		start := time.Now()
		// Wall time includes device suspend. A long gap can hide app returns.
		if previousEnd != 0 && time.Now().UnixMilli()-previousEnd > (sampleTimeout+sampleInterval).Milliseconds() {
			split = true
			evidence = switchEvidence{}
		}
		sampleCtx, cancel := context.WithTimeout(ctx, sampleTimeout)
		var err error
		if mode == nil {
			err = observer.sample(sampleCtx)
		} else {
			err = mode.sample(sampleCtx, &observer)
		}
		cancel()
		recentReclaim := reclaim.sample()
		nowMS := time.Now().UnixMilli()
		lostCoverage := previousEnd != 0 && nowMS-previousEnd > (sampleInterval+sampleTimeout).Milliseconds()
		sender.mu.Lock()
		sender.feedback.sample(observer.events, previousEnd, nowMS, err != nil || lostCoverage)
		sender.mu.Unlock()
		if err != nil {
			split = true
			evidence = switchEvidence{}
		}
		for _, event := range observer.events {
			if local && (event.kind == "app_changed" || event.kind == "page_changed") {
				mode.preview(summary.visit)
			}
			evidence.see(event, summary.visit.Bundle)
			if request := summary.accept(event); request != nil && !local && ctx.Err() == nil {
				request.Memory.Reclaim = recentReclaim
				sender.submit(ctx, *request)
				if updates != nil && err == nil && request.Event.Type == "app_changed" && evidence.confirmed {
					select {
					case updates <- journalEntry{*request, summary.started, split}:
						split = false
					default:
						split = true
						report("behavior_gap", "离线记录队列已满")
					}
				}
			}
		}
		observer.events = nil
		// Attribute a failed sample to the last observed interval. It may have
		// contained a system overlay or a transition we could not observe.
		if err != nil && summary.visit.Activity.SampleErrors != nil {
			(*summary.visit.Activity.SampleErrors)++
		}
		previousEnd = time.Now().UnixMilli()
		if err == nil {
			evidence.lastFocus = observer.focus.Bundle
		}
		if err != nil && ctx.Err() == nil {
			report("sample_error", "%v", err)
		}
		delay := sampleInterval
		if mode != nil && time.Now().Before(mode.activeUntil) {
			delay = 200 * time.Millisecond
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-time.After(delay - time.Since(start)):
		}
	}
}
