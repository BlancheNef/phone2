//go:build roleprobe

package observe

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/BlancheNef/phone2/src/internal/record"
)

// Optional operator tool for role-play experiments. Export only structural
// selectors for visible nodes. Never emit text, hints, images or raw layouts.
func init() {
	if p := os.Getenv("PHONE2_SELECTOR_FILE"); p != "" {
		inspectSample = func(f Foreground, t *ControlNode) {
			data, _ := json.Marshal(selectors(f, t))
			if err := record.SavePrivate(filepath.Dir(p), filepath.Base(p), data); err != nil {
				record.Report("selector_error", "%v", err)
			}
		}
	}
}

func selectors(f Foreground, tree *ControlNode) map[string]any {
	type node struct {
		ID, Type, Bounds string
		Click, Scroll    bool
	}
	var rows []node
	var walk func(*ControlNode)
	walk = func(n *ControlNode) {
		a := n.Attributes
		if a["visible"] == "false" {
			return
		}
		id := a["id"]
		if urlControlID.MatchString(id) {
			id = ""
		}
		if id != "" || a["clickable"] == "true" || a["scrollable"] == "true" || a["type"] == "TextInput" || a["type"] == "TextArea" {
			rows = append(rows, node{id, a["type"], a["bounds"], a["clickable"] == "true", a["scrollable"] == "true"})
		}
		for i := range n.Children {
			walk(&n.Children[i])
		}
	}
	walk(tree)
	return map[string]any{"at": time.Now().Unix(), "bundle": f.Bundle, "path": summarizePage(tree).path, "controls": rows}
}
