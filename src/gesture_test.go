package main

import (
	"encoding/binary"
	"encoding/json"
	"image"
	"strings"
	"testing"
	"time"
)

func TestTouchSingleFinger(t *testing.T) {
	span := touchRange("deviceId:5 | deviceName:input_mt_wrapper | deviceType:19\naxisType:POSITION_Y | minimum:0 | maximum:22655\naxisType:POSITION_X | minimum:0 | maximum:10527\ndeviceName:pen |\naxisType:POSITION_X | minimum:0 | maximum:8")
	if span != image.Pt(10528, 22656) {
		t.Fatal(span)
	}
	dec := touchDecoder{span: span, screen: image.Pt(1316, 2832)}
	send := func(k, c uint16, v, ts uint32) (gesture, bool) {
		var b [24]byte
		binary.LittleEndian.PutUint64(b[:], 1)
		binary.LittleEndian.PutUint64(b[8:], uint64(ts)*1000)
		binary.LittleEndian.PutUint16(b[16:], k)
		binary.LittleEndian.PutUint16(b[18:], c)
		binary.LittleEndian.PutUint32(b[20:], v)
		return dec.decode(b[:])
	}
	for _, scenario := range []string{"tap", "multi", "gap", "swipe"} {
		send(3, 53, 832, 0)
		send(3, 54, 1622, 0)
		send(0, 2, 0, 0)
		if scenario == "multi" {
			send(0, 2, 0, 0)
		}
		send(1, 330, 1, 0)
		send(0, 0, 0, 0)
		if scenario == "gap" {
			send(0, 3, 0, 10)
		}
		if scenario == "swipe" {
			send(3, 54, 4800, 20)
			send(0, 0, 0, 20)
		}
		g, ok := send(1, 330, 0, 44)
		if ok != (scenario == "tap" || scenario == "swipe") {
			t.Fatalf("%s got %v", scenario, ok)
		}
		if ok && (g.from != image.Pt(104, 202) || g.end-g.start != 44) {
			t.Fatal(g)
		}
		if scenario == "swipe" && g.to.Y != 600 {
			t.Fatal(g)
		}
	}
}

func TestCachedGesture(t *testing.T) {
	var h layoutCache
	for _, v := range []struct {
		at    int64
		label string
	}{{100, "history_entry"}, {390, "back"}} {
		h.add(layoutFrame{v.at, image.Pt(1000, 2000), []hitRegion{{image.Rect(0, 0, 1000, 2000), "list", false, true, 1}, {image.Rect(50, 50, 220, 220), v.label, true, false, 2}}})
	}
	p := image.Pt(125, 100)
	for _, c := range []struct {
		g              gesture
		action, target string
	}{
		{gesture{350, 420, p, p}, "tap", "history_entry"},
		{gesture{398, 428, p, p}, "tap", "back"},
		{gesture{398, 1200, p, p}, "long_press", "back"},
		{gesture{10, 90, p, p}, "unknown", "unknown"},
		{gesture{3000, 3050, p, p}, "tap", "unknown"},
		{gesture{440, 480, image.Pt(500, 1700), image.Pt(509, 1000)}, "swipe_up", "list"},
		{gesture{440, 480, image.Pt(0, 1700), image.Pt(500, 1700)}, "side_swipe", "system_edge"},
		{gesture{440, 480, image.Pt(500, 1999), image.Pt(520, 1300)}, "bottom_swipe_up", "system_edge"},
	} {
		x, _ := h.classify(c.g)
		if x.Action != c.action || x.Target != c.target {
			t.Errorf("%+v got %+v", c, x)
		}
	}
}

func TestSequenceInVisitOnly(t *testing.T) {
	var s contextSummary
	f := testCalc
	step := func(kind, target string) *predictionRequest {
		return s.accept(observationEvent{kind: kind, at: time.Unix(1, 0), focus: f, interaction: interaction{"tap", target, 1}})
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
