package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDescribePageOmitsURLControlIDs(t *testing.T) {
	root := ControlNode{}
	for _, id := range []string{"toolbar", "PageFrame#UntitledPage", " https://images.example/cover.jpg?a=1 ", "HTTP://images.example/a", "//cdn.example/a", "data:image/png;base64,abcd", "app://detail/42"} {
		root.Children = append(root.Children, ControlNode{Attributes: map[string]string{"id": id}})
	}
	if got := describePage(&root).VisibleControlIDs; !slices.Equal(got, []string{"PageFrame#UntitledPage", "toolbar"}) {
		t.Fatalf("visible_control_ids = %v", got)
	}
}

func TestWatchSummarizesVisits(t *testing.T) {
	var observer liveObserver
	var summary contextSummary
	var requests []*pageTransition
	start := time.Unix(100, 0)
	flush := func(seconds int) {
		for _, e := range observer.events {
			e.at = start.Add(time.Duration(seconds) * time.Second)
			if p := summary.accept(e); p != nil {
				requests = append(requests, p)
			}
		}
		observer.events = nil
	}
	feed := func(id, bounds string) *ControlNode {
		return &ControlNode{Attributes: map[string]string{"pagePath": "index", "type": "NavBar", "scrollable": "true", "accessibilityId": "list"}, Children: []ControlNode{
			{Attributes: map[string]string{"type": "ListItem", "accessibilityId": id, "bounds": bounds}},
		}}
	}
	article := &ControlNode{Attributes: map[string]string{"pagePath": "index", "type": "NavDestination", "id": "toolbar", "text": "private", "hint": "private", "originalText": "private"}, Children: []ControlNode{
		{Attributes: map[string]string{"visible": "false", "id": "private"}},
	}}
	observer.updateFocus(Foreground{Bundle: "demo.reader", WindowID: "1"})
	observer.updatePage(feed("card1", "[0,10][5,20]"))
	flush(0)
	observer.updatePage(feed("card1", "[0,0][5,10]"))
	flush(1)
	observer.updatePage(feed("card2", "[0,0][5,10]"))
	flush(2)
	observer.updatePage(article)
	flush(3)
	if len(requests) != 0 {
		t.Fatal("同页操作或待确认页面提前触发请求")
	}
	observer.updatePage(article)
	flush(4)
	if len(requests) != 1 {
		t.Fatalf("换页后得到 %d 份请求", len(requests))
	}
	p := requests[0]
	if p.Trigger != "page_changed" || p.Previous.MovedFrames != 1 || p.Previous.ChangedFrames != 1 || p.Previous.DurationMS != 4000 || p.Current.Path != "index" {
		t.Fatalf("换页摘要不符: %+v", p)
	}
	data, err := json.Marshal(p)
	if err != nil || strings.Contains(string(data), "private") || !strings.Contains(string(data), "toolbar") {
		t.Fatalf("页面线索不符: %s (%v)", data, err)
	}
	observer.updateFocus(Foreground{Bundle: "demo.calc", WindowID: "2"})
	flush(8)
	observer.updatePage(feed("button", "[0,0][5,10]"))
	flush(9)
	observer.updatePage(feed("button", "[0,0][5,10]"))
	flush(10)
	if len(requests) != 2 || requests[1].Trigger != "app_changed" || requests[1].Current == nil || requests[1].Previous.Bundle != "demo.reader" || requests[1].Previous.MovedFrames != 0 || requests[1].Previous.DurationMS != 4000 {
		t.Fatalf("切 App 的请求数或摘要不符: %+v", requests)
	}
	// 新窗口缺少可用结构时只发一次，后续成功建立基准也不重复。
	observer.updateFocus(Foreground{Bundle: "demo.reader", WindowID: "1"})
	observer.updatePage(&ControlNode{})
	flush(12)
	observer.updatePage(article)
	flush(13)
	if len(requests) != 3 || requests[2].Current != nil || strings.Join(summary.recent, ",") != "demo.calc,demo.reader" {
		t.Fatalf("缺页回退或近期应用不符: %+v %v", requests, summary.recent)
	}
}
