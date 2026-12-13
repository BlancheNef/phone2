package main

import (
	"regexp"
	"slices"
	"time"
)

// Count visible UI capabilities, independently of whether an action was taken.
type visibleStructure struct {
	Nodes      int            `json:"nodes"`
	Clickable  int            `json:"clickable_nodes"`
	Scrollable int            `json:"scrollable_nodes"`
	Types      map[string]int `json:"type_counts"`
}

func (s *visibleStructure) count(attrs map[string]string) {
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

// These are storage and payload budgets, not behavioral thresholds.
const indexedVisits = 108 // the 12 detailed visits plus up to 96 older ones
const earlierPerApp = 3
const landmarksPerVisit = 24

var landmark = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,95}$`)

type earlierVisit struct {
	pageVisit
	PreviousBundle string `json:"previous_observed_bundle,omitempty"`
	EndedAgoMS     int64  `json:"ended_ago_ms"`
}
type indexedVisit struct {
	item  earlierVisit
	ended time.Time
}
type visitIndex []indexedVisit

func (h *visitIndex) add(v pageVisit, previous string, ended time.Time) {
	// cloud2 对 earlier_visits 的活动字段采用白名单，交互仅用于近期轨迹。
	v.Activity.Sequence = nil
	if v.Page != nil {
		p := *v.Page
		p.VisibleControlIDs = nil
		for _, id := range v.Page.VisibleControlIDs {
			if landmark.MatchString(id) {
				p.VisibleControlIDs = append(p.VisibleControlIDs, id)
				if len(p.VisibleControlIDs) == landmarksPerVisit {
					break
				}
			}
		}
		v.Page = &p
	}
	*h = append(*h, indexedVisit{earlierVisit{pageVisit: v, PreviousBundle: previous}, ended})
	if len(*h) > indexedVisits {
		*h = (*h)[1:]
	}
}

func (h visitIndex) selectFor(firstRecent uint64, current, departed string, now time.Time) []earlierVisit {
	var matches []earlierVisit
	counts := map[string]int{}
	for i := len(h) - 1; i >= 0; i-- {
		r := h[i].item
		if r.ID >= firstRecent || (r.Bundle != current && r.Bundle != departed) || counts[r.Bundle] >= earlierPerApp {
			continue
		}
		r.EndedAgoMS = now.UnixMilli() - h[i].ended.UnixMilli()
		if r.EndedAgoMS < 0 {
			continue
		}
		counts[r.Bundle]++
		matches = append(matches, r)
	}
	slices.Reverse(matches)
	return matches
}
