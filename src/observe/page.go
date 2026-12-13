package observe

import (
	"maps"
	"regexp"
	"slices"
	"strings"
)

type PageClues struct {
	Structure         *VisibleStructure `json:"structure,omitempty"`
	Path              string            `json:"path,omitempty"`
	Containers        []string          `json:"containers,omitempty"`
	VisibleControlIDs []string          `json:"visible_control_ids,omitempty"`
}

// 仅匹配 ID 开头的 URL 形式，保留 PageFrame#UntitledPage 等组件名。
var urlControlID = regexp.MustCompile(`(?i)^([a-z][a-z0-9+.-]*://|//|data:|blob:|mailto:|tel:)`)

func DescribePage(tree *ControlNode) PageClues {
	summary := summarizePage(tree)
	ids := make(map[string]bool)
	structure := VisibleStructure{Types: map[string]int{}}
	var walk func(*ControlNode)
	walk = func(node *ControlNode) {
		if node.Attributes["visible"] == "false" {
			return
		}
		structure.count(node.Attributes)
		if id := strings.TrimSpace(node.Attributes["id"]); id != "" && !urlControlID.MatchString(id) {
			ids[id] = true
		}
		for i := range node.Children {
			walk(&node.Children[i])
		}
	}
	walk(tree)
	return PageClues{Structure: &structure, Path: summary.path, Containers: slices.Sorted(maps.Keys(summary.containers)), VisibleControlIDs: slices.Sorted(maps.Keys(ids))}
}

// Count visible UI capabilities, independently of whether an action was taken.
type VisibleStructure struct {
	Nodes      int            `json:"nodes"`
	Clickable  int            `json:"clickable_nodes"`
	Scrollable int            `json:"scrollable_nodes"`
	Types      map[string]int `json:"type_counts"`
}

func (s *VisibleStructure) count(attrs map[string]string) {
	s.Nodes++
	if attrs["clickable"] == "true" {
		s.Clickable++
	}
	if attrs["scrollable"] == "true" {
		s.Scrollable++
	}
	t := attrs["type"]
	switch t {
	case "Text", "Image", "TextInput", "TextArea", "RichEditor", "Button", "Search", "SearchField", "List", "ListItem", "Grid", "GridItem", "Web", "NavBar", "NavDestination", "Tabs", "Scroll", "Swiper", "Video", "Toggle", "Checkbox":
	default:
		t = "other"
	}
	s.Types[t]++
}

var landmark = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,95}$`)

func ValidLandmark(id string) bool { return landmark.MatchString(id) }
