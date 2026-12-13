//go:build roleprobe

package observe

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSelectorsExportOnlyVisibleStructuralFields(t *testing.T) {
	root := ControlNode{Attributes: map[string]string{"pagePath": "pages/detail"}, Children: []ControlNode{
		{Attributes: map[string]string{"type": "TextInput", "id": "search_box", "hint": "private-hint", "text": "private-text", "originalText": "private-original"}},
		{Attributes: map[string]string{"type": "Image", "clickable": "true", "id": "https://example.org/private-image"}},
		{Attributes: map[string]string{"visible": "false"}, Children: []ControlNode{
			{Attributes: map[string]string{"id": "private-hidden"}},
		}},
	}}
	raw, err := json.Marshal(selectors(Foreground{Bundle: "test.app"}, &root))
	if err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{"private-", "https://", "originalText"} {
		if strings.Contains(string(raw), token) {
			t.Fatalf("export contained excluded token %q", token)
		}
	}
	for _, token := range []string{"search_box", "TextInput", "Image", "pages/detail", "test.app"} {
		if !strings.Contains(string(raw), token) {
			t.Fatalf("missing structural token %q", token)
		}
	}
}
