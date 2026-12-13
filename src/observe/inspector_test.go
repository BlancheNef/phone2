package observe

import (
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"strings"
	"testing"
)

var testCalc = Foreground{Bundle: "com.huawei.hmos.calculator", WindowID: "198", PID: 77}

const header = "WinId: 198\nbundleName:com.huawei.hmos.calculator\nisPrivacyMode: false\n"

func inspectorNode(kind, id string, kids, x, y, w, h, visible int) string {
	return fmt.Sprintf(`  |-> %s childSize:%d
   | ID: 12
   | compid: %s
   | text: private
   | accessibilityText: private
   | originalText: private
   | hint: private
   | left: %d.000
   | top: %d.000
   | width: %d.000
   | height: %d.000
   | visible: %d
   | clickable: 1
   | scrollable: 0
   | childTree: -1
`, kind, kids, id, x, y, w, h, visible)
}

func TestInspectorOverlap(t *testing.T) {
	for _, c := range []struct {
		name              string
		bar, barX, destX  int
		target, container string
	}{
		{"hidden ancestor", 0, 0, 0, "back", "/NavDestination"},
		{"enter transition", 1, -20, 0, "back", "/NavDestination"},
		{"return transition", 1, 0, 50, "history_entry", "/NavBar"},
	} {
		t.Run(c.name, func(t *testing.T) {
			input := header + inspectorNode("root", "", 2, 0, 0, 100, 200, 1) +
				inspectorNode("NavBar", "", 1, c.barX, 0, 100, 200, c.bar) + inspectorNode("Button", "id_history_record_go", 0, 4, 5, 22, 17, 1) +
				inspectorNode("NavDestination", "", 1, c.destX, 0, 100, 200, 1) + inspectorNode("Button", "id_history_back_icon", 0, 5, 6, 20, 20, 1)
			tree, frame, err := parseInspector(strings.NewReader(input), testCalc, image.Pt(100, 200))
			if err != nil {
				t.Fatal(err)
			}
			if got := frame.hit(image.Pt(8, 8), false); got != c.target {
				t.Fatalf("hit %s", got)
			}
			s := summarizePage(tree)
			if len(s.containers) != 1 || !s.containers[c.container] {
				t.Fatal(s)
			}
			b, _ := json.Marshal(tree)
			if strings.Contains(string(b), "private") {
				t.Fatal("content retained")
			}
		})
	}
}

func TestInspectorClippingAndPrivacy(t *testing.T) {
	page := header + inspectorNode("root", "", 3, 0, 0, 100, 200, 1) + inspectorNode("Button", "keyCode_7", 0, -10, 12, 30, 32, 1) + inspectorNode("Button", "offscreen", 0, 101, 8, 20, 10, 1) + inspectorNode("Button", "https://private", 0, 55, 70, 10, 15, 1)
	parse := func(s string) (*ControlNode, layoutFrame, error) {
		return parseInspector(strings.NewReader(s), testCalc, image.Pt(100, 200))
	}
	tree, f, err := parse(page)
	if err != nil {
		t.Fatal(err)
	}
	if len(tree.Children) != 2 || tree.Children[0].Attributes["bounds"] != "[0,12][20,44]" || f.hit(image.Pt(7, 13), false) != "digit" {
		t.Fatal("bad clipping")
	}
	b, _ := json.Marshal(tree)
	if strings.Contains(string(b), "keyCode_") || strings.Contains(string(b), "private") {
		t.Fatal("key or content retained")
	}
	if _, _, err = parse(strings.Replace(page, "false", "true", 1)); !errors.Is(err, errPrivateWindow) {
		t.Fatal(err)
	}
	for _, bad := range []string{page[:len(page)-20], strings.Replace(page, "198", "199", 1), strings.Replace(page, "childSize:3", "childSize:2", 1), strings.Replace(page, "childSize:3", "childSize:4", 1), ""} {
		if _, _, err = parse(bad); err == nil {
			t.Fatal("accepted broken layout")
		}
	}
}
