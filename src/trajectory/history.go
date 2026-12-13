package trajectory

import (
	"slices"
	"time"

	"github.com/BlancheNef/phone2/src/observe"
)

// These are storage and payload budgets, not behavioral thresholds.
const indexedVisits = 108 // the 12 detailed visits plus up to 96 older ones
const earlierPerApp = 3
const landmarksPerVisit = 24

type EarlierVisit struct {
	Visit
	PreviousBundle string `json:"previous_observed_bundle,omitempty"`
	EndedAgoMS     int64  `json:"ended_ago_ms"`
}
type indexedVisit struct {
	item  EarlierVisit
	ended time.Time
}
type Index []indexedVisit

func (h *Index) Add(v Visit, previous string, ended time.Time) {
	// cloud2 对 earlier_visits 的活动字段采用白名单，交互仅用于近期轨迹。
	v.Activity.Sequence = nil
	if v.Page != nil {
		p := *v.Page
		p.VisibleControlIDs = nil
		for _, id := range v.Page.VisibleControlIDs {
			if observe.ValidLandmark(id) {
				p.VisibleControlIDs = append(p.VisibleControlIDs, id)
				if len(p.VisibleControlIDs) == landmarksPerVisit {
					break
				}
			}
		}
		v.Page = &p
	}
	*h = append(*h, indexedVisit{EarlierVisit{Visit: v, PreviousBundle: previous}, ended})
	if len(*h) > indexedVisits {
		*h = (*h)[1:]
	}
}

func (h Index) SelectFor(firstRecent uint64, current, departed string, now time.Time) []EarlierVisit {
	var matches []EarlierVisit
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
