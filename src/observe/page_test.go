package observe

import (
	"slices"
	"testing"
)

func TestDescribePageOmitsURLControlIDs(t *testing.T) {
	root := ControlNode{}
	for _, id := range []string{"toolbar", "PageFrame#UntitledPage", " https://images.example/cover.jpg?a=1 ", "HTTP://images.example/a", "//cdn.example/a", "data:image/png;base64,abcd", "app://detail/42"} {
		root.Children = append(root.Children, ControlNode{Attributes: map[string]string{"id": id}})
	}
	if got := DescribePage(&root).VisibleControlIDs; !slices.Equal(got, []string{"PageFrame#UntitledPage", "toolbar"}) {
		t.Fatalf("visible_control_ids = %v", got)
	}
}
