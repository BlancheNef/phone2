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
	var requests []*predictionRequest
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
	if p.Event.Type != "page_changed" || p.Trajectory[0].Activity.MovedFrames != 1 || p.Trajectory[0].Activity.ChangedFrames != 1 || p.Trajectory[0].DurationMS != 4000 || p.Current.Page.Path != "index" {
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
	if len(requests) != 2 || requests[1].Event.Type != "app_changed" || requests[1].Current.Page == nil || requests[1].Trajectory[1].Bundle != "demo.reader" || requests[1].Trajectory[1].Activity.MovedFrames != 0 || requests[1].Trajectory[1].DurationMS != 4000 {
		t.Fatalf("切 App 的请求数或摘要不符: %+v", requests)
	}
	// 新窗口缺少可用结构时只发一次，后续成功建立基准也不重复。
	observer.updateFocus(Foreground{Bundle: "demo.reader", WindowID: "1"})
	observer.updatePage(&ControlNode{})
	flush(12)
	observer.updatePage(article)
	flush(13)
	if len(requests) != 3 || requests[2].Current.Page != nil || strings.Join(summary.recent, ",") != "demo.calc,demo.reader" {
		t.Fatalf("缺页回退或近期应用不符: %+v %v", requests, summary.recent)
	}
}

func TestMemorySnapshot(t *testing.T) {
	m, err := parseMemory("MemTotal: 11712616 kB\nMemFree: 12 kB\nMemAvailable: 1805312 kB\n")
	if err != nil || m != (memorySnapshot{TotalMiB: 11438, AvailableMiB: 1763, AvailablePct: 15.4}) {
		t.Fatalf("snapshot %+v, err=%v", m, err)
	}
	if _, err := parseMemory("MemAvailable: 1805312 kB\n"); err == nil {
		t.Fatal("missing MemTotal accepted")
	}
}

// 重放实测停留边界；用代表性的控件类型表达正文、计算器和首页。
func replayReadingVisits() *predictionRequest {
	var s contextSummary
	base := time.Unix(0, 0)
	emit := func(ms int, kind, app, container string) *predictionRequest {
		e := observationEvent{at: base.Add(time.Duration(ms) * time.Millisecond), kind: kind, focus: Foreground{Bundle: app}}
		if container != "" {
			e.tree = &ControlNode{Attributes: map[string]string{"type": container}}
		}
		return s.accept(e)
	}
	const reader = "com.zhihu.hmos"
	const calc = "com.huawei.hmos.calculator"
	emit(0, "foreground", reader, "")
	emit(0, "baseline", reader, "NavDestination")
	emit(3948, "app_changed", calc, "")
	emit(3950, "baseline", calc, "NavBar")
	emit(16602, "app_changed", reader, "")
	emit(16650, "baseline", reader, "NavDestination")
	return emit(32223, "page_changed", reader, "NavBar")
}

func TestReadingVisits(t *testing.T) {
	p := replayReadingVisits()
	if len(p.Trajectory) != 3 || p.Event != (transitionEvent{Type: "page_changed", From: 3, To: 4}) || p.Current.ID != 4 || p.Current.Page.Containers[0] != "/NavBar" {
		t.Fatalf("unexpected request %+v", p)
	}
	for i, ms := range []int64{3948, 12654, 15621} {
		v := p.Trajectory[i]
		if v.ID != uint64(i+1) || v.DurationMS != ms {
			t.Fatalf("unexpected visit %+v", v)
		}
	}
	if p.Trajectory[0].EnteredBy != "observation_started" || p.Trajectory[2].EnteredBy != "app_changed" || p.LastDecision != nil {
		t.Fatal("incorrect cold-start history")
	}
}

func TestRequestSizeKeepsTransition(t *testing.T) {
	p := replayReadingVisits()
	p.Trajectory[0].Page = &pageClues{Path: strings.Repeat("x", 128*1024)}
	raw, err := p.encode()
	if err != nil {
		t.Fatal(err)
	}
	var decoded predictionRequest
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.Trajectory) != 2 || decoded.Trajectory[1].ID != decoded.Event.From || len(p.Trajectory) != 3 {
		t.Fatal("incorrect history trimming")
	}
}
