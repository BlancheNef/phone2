package trajectory

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/BlancheNef/phone2/src/observe"
)

func TestWatchSummarizesVisits(t *testing.T) {
	var observer observe.Observer
	var summary Summary
	var requests []*Snapshot
	start := time.Unix(100, 0)
	flush := func(seconds int) {
		for _, e := range observer.TakeEvents() {
			e.At = start.Add(time.Duration(seconds) * time.Second)
			if p := summary.Accept(e); p != nil {
				requests = append(requests, p)
			}
		}

	}
	feed := func(id, bounds string) *observe.ControlNode {
		return &observe.ControlNode{Attributes: map[string]string{"pagePath": "index", "type": "NavBar", "scrollable": "true", "accessibilityId": "list"}, Children: []observe.ControlNode{
			{Attributes: map[string]string{"type": "ListItem", "accessibilityId": id, "bounds": bounds}},
		}}
	}
	article := &observe.ControlNode{Attributes: map[string]string{"pagePath": "index", "type": "NavDestination", "id": "toolbar", "text": "private", "hint": "private", "originalText": "private"}, Children: []observe.ControlNode{
		{Attributes: map[string]string{"visible": "false", "id": "private"}},
	}}
	observer.UpdateFocus(observe.Foreground{Bundle: "demo.reader", WindowID: "1"})
	observer.UpdatePage(feed("card1", "[0,10][5,20]"))
	flush(0)
	observer.UpdatePage(feed("card1", "[0,0][5,10]"))
	flush(1)
	observer.UpdatePage(feed("card2", "[0,0][5,10]"))
	flush(2)
	observer.UpdatePage(article)
	flush(3)
	if len(requests) != 0 {
		t.Fatal("同页操作或待确认页面提前触发请求")
	}
	observer.UpdatePage(article)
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
	observer.UpdateFocus(observe.Foreground{Bundle: "demo.calc", WindowID: "2"})
	flush(8)
	observer.UpdatePage(feed("button", "[0,0][5,10]"))
	flush(9)
	observer.UpdatePage(feed("button", "[0,0][5,10]"))
	flush(10)
	if len(requests) != 2 || requests[1].Event.Type != "app_changed" || requests[1].Current.Page == nil || requests[1].Trajectory[1].Bundle != "demo.reader" || requests[1].Trajectory[1].Activity.MovedFrames != 0 || requests[1].Trajectory[1].DurationMS != 4000 {
		t.Fatalf("切 App 的请求数或摘要不符: %+v", requests)
	}
	// 新窗口缺少可用结构时只发一次，后续成功建立基准也不重复。
	observer.UpdateFocus(observe.Foreground{Bundle: "demo.reader", WindowID: "1"})
	observer.UpdatePage(&observe.ControlNode{})
	flush(12)
	observer.UpdatePage(article)
	flush(13)
	if len(requests) != 3 || requests[2].Current.Page != nil || strings.Join(summary.recent, ",") != "demo.calc,demo.reader" {
		t.Fatalf("缺页回退或近期应用不符: %+v %v", requests, summary.recent)
	}
}

func TestSequenceInVisitOnly(t *testing.T) {
	var s Summary
	f := observe.Foreground{Bundle: "demo.calc"}
	step := func(kind, target string) *Snapshot {
		return s.Accept(observe.Event{Kind: kind, At: time.Unix(1, 0), Focus: f, Interaction: observe.Interaction{Action: "tap", Target: target, Count: 1}})
	}
	step("foreground", "")
	for _, label := range []string{"digit", "digit", "operator", "digit"} {
		if step("interaction", label) != nil {
			t.Fatal("touch triggered prediction")
		}
	}
	f.Bundle = "demo.settings"
	step("app_changed", "")
	p := step("baseline", "")
	seq := p.Trajectory[0].Activity.Sequence
	if len(seq) != 3 || seq[0].Count != 2 || len(s.past[0].item.Activity.Sequence) != 0 {
		t.Fatal(seq)
	}
	b, _ := json.Marshal(p)
	if !strings.Contains(string(b), "interaction_sequence") {
		t.Fatal("missing sequence")
	}
	for i := range 100 {
		step("interaction", []string{"control", "list"}[i%2])
	}
	if len(s.visit.Activity.Sequence) != maxSequence || len(seq) != 3 {
		t.Fatal("sequence budget or isolation")
	}
}
