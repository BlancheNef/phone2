package trajectory

import (
	"slices"
	"time"

	"github.com/BlancheNef/phone2/src/observe"
)

type Location struct {
	ID     uint64             `json:"visit_id"`
	Bundle string             `json:"bundle"`
	Page   *observe.PageClues `json:"page,omitempty"`
}

type Activity struct {
	Sequence      []observe.Interaction `json:"interaction_sequence,omitempty"`
	SampleErrors  *int                  `json:"sample_errors,omitempty"`
	MovedFrames   int                   `json:"list_moved_frames"`
	ChangedFrames int                   `json:"items_changed_frames"`
}

type Visit struct {
	Location
	EnteredBy  string   `json:"entered_by"`
	DurationMS int64    `json:"observed_duration_ms"`
	Activity   Activity `json:"activity"`
	LeftBy     string   `json:"left_by"`
}

type Transition struct {
	Type string `json:"type"`
	From uint64 `json:"from_visit_id"`
	To   uint64 `json:"to_visit_id"`
}

// Snapshot contains only the evidence available at a page or app transition.
type Snapshot struct {
	Earlier    []EarlierVisit `json:"earlier_visits,omitempty"`
	Event      Transition     `json:"event"`
	Trajectory []Visit        `json:"trajectory"`
	Current    Location       `json:"current"`
	Recent     []string       `json:"recently_visible"`
}

const RecentLimit = 12

type Summary struct {
	past    Index
	started time.Time
	visit   Visit
	recent  []string
	history []Visit
	pending bool
}

func (s *Summary) Accept(e observe.Event) *Snapshot {
	switch e.Kind {
	case "interaction":
		if e.Focus.Bundle == s.visit.Bundle {
			s.visit.Activity.appendInteraction(e.Interaction)
		}
	case "same_page_list_moved":
		s.visit.Activity.MovedFrames++
	case "same_page_items_changed":
		s.visit.Activity.ChangedFrames++
	case "foreground", "app_changed", "page_changed":
		entry := e.Kind
		if e.Kind == "foreground" {
			entry = "observation_started"
		} else {
			s.visit.DurationMS = e.At.Sub(s.started).Milliseconds()
			s.visit.LeftBy = e.Kind
			var preceding string
			if n := len(s.history); n > 0 {
				preceding = s.history[n-1].Bundle
			}
			s.past.Add(s.visit, preceding, e.At)
			s.history = append(s.history, s.visit)
			if len(s.history) > RecentLimit {
				s.history = s.history[1:]
			}
			s.pending = true
		}
		s.visit = Visit{Location: Location{ID: s.visit.ID + 1, Bundle: e.Focus.Bundle}, EnteredBy: entry}
		s.visit.Activity.SampleErrors = new(int)
		s.started = e.At
		if e.Kind != "page_changed" {
			const recentAppLimit = 12
			s.recent = slices.DeleteFunc(s.recent, func(app string) bool { return app == e.Focus.Bundle })
			s.recent = append(s.recent, e.Focus.Bundle)
			if len(s.recent) > recentAppLimit {
				s.recent = s.recent[1:]
			}
			return nil
		}
		fallthrough
	case "baseline", "page_unavailable":
		if e.Tree != nil {
			clues := observe.DescribePage(e.Tree)
			s.visit.Page = &clues
		}
		if s.pending {
			s.pending = false
			last := s.history[len(s.history)-1]
			return &Snapshot{
				Earlier: s.past.SelectFor(s.history[0].ID, s.visit.Bundle, last.Bundle, e.At),
				Event:   Transition{Type: last.LeftBy, From: last.ID, To: s.visit.ID},
				Current: s.visit.Location, Trajectory: slices.Clone(s.history), Recent: slices.Clone(s.recent),
			}
		}
	}
	return nil
}

func (s *Summary) Current() Visit     { return s.visit }
func (s *Summary) Started() time.Time { return s.started }
func (s *Summary) SampleFailed() {
	if n := s.visit.Activity.SampleErrors; n != nil {
		(*n)++
	}
}
