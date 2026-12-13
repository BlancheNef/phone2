package main

import (
	"testing"

	"github.com/BlancheNef/phone2/src/observe"
)

func TestSwitchCanPrecedePageByOneSample(t *testing.T) {
	e := switchEvidence{lastFocus: "demo.calendar"}
	e.see(observe.Event{Kind: "app_changed"}, "demo.calendar")
	e.lastFocus = "demo.calc"
	e.see(observe.Event{Kind: "baseline"}, "demo.calc")
	if !e.confirmed {
		t.Fatal("later baseline lost a confirmed boundary")
	}
	e = switchEvidence{} // gap before the next page
	e.see(observe.Event{Kind: "baseline"}, "demo.calc")
	if e.confirmed {
		t.Fatal("gap manufactured a departure")
	}
}
