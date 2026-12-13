package observe

import (
	"image"
	"testing"
)

func TestOptInAndDisplay(t *testing.T) {
	if mode, err := newInteractionMode(nil, false); err != nil || mode != nil {
		t.Fatal("watch enabled implicitly")
	}
	for _, apps := range [][]string{nil, {"*"}, {"com.ohos.sceneboard"}, {"com.example.inputmethod"}} {
		if _, err := newInteractionMode(apps, true); err == nil {
			t.Fatal("accepted", apps)
		}
	}
	m, err := newInteractionMode([]string{testCalc.Bundle}, true)
	if err != nil || !m.apps[testCalc.Bundle] || !m.local {
		t.Fatal(err)
	}
	desktop := "SCBDesktop8 0 3590 13 2001 1 0 2 0 [ 0 0 1316 2832 ]"
	for _, name := range []string{"softKeyboard1", "SCBScreenLock13", "SCBKeyboardPanel"} {
		inactive := name + " 0 3590 4 2134 1 0 -1 0 [ 0 0 1316 2832 ]"
		active := name + " 0 3590 4 2134 1 0 2200 0 [ 0 0 1316 2832 ]"
		if d := displayFrom([]string{desktop, inactive}); d.blocked || d.size != image.Pt(1316, 2832) {
			t.Fatal(d)
		}
		if !displayFrom([]string{desktop, active}).blocked {
			t.Fatal("blocked overlay missed")
		}
	}
}

// 复现手机上历史入口与返回按钮位置重叠，第二次按下只比新树晚 8ms。
func TestGestureAcrossPageBoundary(t *testing.T) {
	f := testCalc
	var o Observer

	o.UpdateFocus(f)
	node := func(typ string) *ControlNode { return &ControlNode{Attributes: map[string]string{"type": typ}} }
	o.UpdatePage(node("NavBar"))
	input := make(chan gesture, 2)
	p := image.Pt(100, 150)
	input <- gesture{202, 243, p, p}
	input <- gesture{489, 530, p, p}
	m := interactionMode{focus: f, input: input}
	for _, x := range []struct {
		at    int64
		label string
	}{{100, "history_entry"}, {481, "back"}} {
		m.cache.add(layoutFrame{x.at, image.Pt(1316, 2832), []hitRegion{{image.Rect(50, 100, 200, 280), x.label, true, false, 1}}})
	}
	m.drain(&o, node("NavDestination"), 481)
	events := o.TakeEvents()
	if len(events) != 5 || events[2].Interaction.Target != "history_entry" || events[3].Kind != "page_changed" || events[4].Interaction.Target != "back" {
		t.Fatalf("events out of order: %+v", events)
	}
	m.reset()
	if len(m.cache) != 0 || m.input != nil {
		t.Fatal("stale frames after reset")
	}
}
