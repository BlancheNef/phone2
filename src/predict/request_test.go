package predict

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/BlancheNef/phone2/src/observe"
	"github.com/BlancheNef/phone2/src/trajectory"
)

// 重放实测停留边界；用代表性的控件类型表达正文、计算器和首页。
func replayReadingVisits() *Request {
	var s trajectory.Summary
	base := time.Unix(0, 0)
	emit := func(ms int, kind, app, container string) *trajectory.Snapshot {
		e := observe.Event{At: base.Add(time.Duration(ms) * time.Millisecond), Kind: kind, Focus: observe.Foreground{Bundle: app}}
		if container != "" {
			e.Tree = &observe.ControlNode{Attributes: map[string]string{"type": container}}
		}
		return s.Accept(e)
	}
	const reader = "com.zhihu.hmos"
	const calc = "com.huawei.hmos.calculator"
	emit(0, "foreground", reader, "")
	emit(0, "baseline", reader, "NavDestination")
	emit(3948, "app_changed", calc, "")
	emit(3950, "baseline", calc, "NavBar")
	emit(16602, "app_changed", reader, "")
	emit(16650, "baseline", reader, "NavDestination")
	p := NewRequest(*emit(32223, "page_changed", reader, "NavBar"))
	return &p
}

func TestReadingVisits(t *testing.T) {
	p := replayReadingVisits()
	if len(p.Trajectory) != 3 || p.Event != (trajectory.Transition{Type: "page_changed", From: 3, To: 4}) || p.Current.ID != 4 || p.Current.Page.Containers[0] != "/NavBar" {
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
	p.Trajectory[0].Page = &observe.PageClues{Path: strings.Repeat("x", 128*1024)}
	raw, err := p.Encode()
	if err != nil {
		t.Fatal(err)
	}
	var decoded Request
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.Trajectory) != 2 || decoded.Trajectory[1].ID != decoded.Event.From || len(p.Trajectory) != 3 {
		t.Fatal("incorrect history trimming")
	}
}

func TestEarlierVisitsOnLivePath(t *testing.T) {
	var s trajectory.Summary
	start := time.Unix(100, 0)
	var last *trajectory.Snapshot
	for i := 1; i <= 18; i++ {
		bundle := "demo.other"
		if i == 1 || i == 18 {
			bundle = "demo.note"
		}
		k := "app_changed"
		if i == 1 {
			k = "foreground"
		}
		at := start.Add(time.Duration(i) * time.Second)
		s.Accept(observe.Event{Kind: k, At: at, Focus: observe.Foreground{Bundle: bundle}})
		root := &observe.ControlNode{Attributes: map[string]string{"type": "RichEditor", "id": "editor", "text": "private_body", "clickable": "true"}, Children: []observe.ControlNode{
			{Attributes: map[string]string{"visible": "false", "type": "Password", "id": "hidden_text"}},
			{Attributes: map[string]string{"id": "https://example.org/private_url"}},
		}}
		last = s.Accept(observe.Event{Kind: "baseline", At: at, Tree: root})
	}
	if last == nil || len(last.Trajectory) != 12 || len(last.Earlier) != 4 {
		t.Fatalf("history selection: %+v", last)
	}
	e := last.Earlier[0]
	if e.ID != 1 || e.EndedAgoMS != 16000 || e.Page.Structure.Nodes != 2 || e.Page.Structure.Types["RichEditor"] != 1 || e.Page.Structure.Clickable != 1 {
		t.Fatalf("earlier=%+v", e)
	}
	raw, err := NewRequest(*last).Encode()
	if err != nil || strings.Contains(string(raw), "private_") || strings.Contains(string(raw), "hidden_text") {
		t.Fatal("unexpected fields", err)
	}
	for _, v := range last.Earlier {
		if v.ID >= last.Trajectory[0].ID {
			t.Fatal("overlap")
		}
	}
	// Old details must never displace the detailed recent trajectory under the HTTP limit.
	last.Earlier[0].Page = &observe.PageClues{Path: strings.Repeat("x", 128*1024)}
	raw, err = NewRequest(*last).Encode()
	var decoded Request
	if err != nil || json.Unmarshal(raw, &decoded) != nil || len(decoded.Earlier) != 3 || len(decoded.Trajectory) != 12 {
		t.Fatal("budget trimming", err)
	}
}
