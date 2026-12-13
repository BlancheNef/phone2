package predict

import (
	"encoding/json"
	"slices"
	"time"

	"github.com/BlancheNef/phone2/src/action"
	"github.com/BlancheNef/phone2/src/observe"
	"github.com/BlancheNef/phone2/src/resource"
	"github.com/BlancheNef/phone2/src/trajectory"
)

const feedbackWindowMS = int64(action.RetainDuration / time.Millisecond)

type sceneForecast struct {
	Task        string `json:"task"`
	Alternative string `json:"alternative"`
	Check       string `json:"check_next"`
}
type resourceFeedback struct {
	Status         string           `json:"execution_status,omitempty"`
	Action         string           `json:"action"`
	Target         string           `json:"considered_target"`
	Reason         string           `json:"reason"`
	Window         int64            `json:"window_ms"`
	Elapsed        int64            `json:"elapsed_since_reply_ms"`
	Outcome        string           `json:"outcome"`
	ReturnOffset   *int64           `json:"return_offset_ms,omitempty"`
	ObservedReturn *candidateReturn `json:"observed_candidate_return,omitempty"`
}
type candidateReturn struct {
	Bundle string `json:"bundle"`
	Offset int64  `json:"after_reply_ms"`
}
type predictionFeedback struct {
	ForVisit uint64           `json:"for_visit_id"`
	Scene    sceneForecast    `json:"scene"`
	Resource resourceFeedback `json:"resource"`
}

type forecastRound struct {
	status                 string
	id                     uint64
	bundle                 string
	start, ready           int64
	firstEntry             map[string]int64 // app changes only, including while HTTP was in flight
	afterReply             map[string]int64
	candidates             []string // actual retain candidates of the issued request
	killCandidates         []string // only targets sent for this visit
	gap                    bool
	scene                  sceneForecast
	action, target, reason string
}

// Installed apps are added by Build on the async path. Use what
// actually went on the wire, not a guessed candidate or today's app list.
func (s *Sender) CaptureCandidates(id uint64, body []byte) {
	var sent struct {
		Recent         []string        `json:"recently_visible"`
		Installed      []string        `json:"installed"`
		KillCandidates []string        `json:"kill_candidates"`
		Memory         resource.Memory `json:"memory"`
	}
	if json.Unmarshal(body, &sent) != nil {
		return
	}
	installed := make(map[string]bool, len(sent.Installed))
	for _, b := range sent.Installed {
		installed[b] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.feedback {
		r := &s.feedback[i]
		if r.id == id {
			r.candidates = nil
			r.killCandidates = allowedKills(r.bundle, sent.Recent, sent.Installed, sent.Memory, sent.KillCandidates)
			for _, b := range sent.Recent {
				if b != r.bundle && installed[b] {
					r.candidates = append(r.candidates, b)
				}
			}
			return
		}
	}
}

type feedbackHistory []forecastRound

func (h *feedbackHistory) start(p Request, now int64) *predictionFeedback {
	var prior *predictionFeedback
	if len(p.Trajectory) > 0 {
		from := p.Trajectory[len(p.Trajectory)-1].Bundle
		for i := len(*h) - 1; i >= 0; i-- {
			r := &(*h)[i]
			if r.ready == 0 || r.ready > now || r.id >= p.Current.ID ||
				!slices.ContainsFunc(p.Trajectory, func(v trajectory.Visit) bool { return v.ID == r.id }) {
				continue
			}
			if r.bundle == from || r.bundle == p.Current.Bundle || r.target == from || r.target == p.Current.Bundle {
				prior = r.snapshot(now)
				break
			}
		}
	}
	*h = append(*h, forecastRound{id: p.Current.ID, bundle: p.Current.Bundle, start: now, firstEntry: map[string]int64{}})
	if len(*h) > trajectory.RecentLimit {
		*h = (*h)[1:]
	}
	return prior
}

func (h feedbackHistory) sample(events []observe.Event, previous, now int64, gap bool) {
	for i := range h {
		r := &h[i]
		end := now
		if r.ready != 0 {
			end = min(now, r.ready+feedbackWindowMS)
		}
		if previous != 0 && gap && previous < end && now >= r.start {
			r.gap = true
		}
		for _, e := range events {
			t := e.At.UnixMilli()
			if e.Kind == "app_changed" && t >= r.start && t <= end {
				if r.ready != 0 && t > r.ready {
					if _, ok := r.afterReply[e.Focus.Bundle]; !ok {
						r.afterReply[e.Focus.Bundle] = t
					}
				}
				if _, ok := r.firstEntry[e.Focus.Bundle]; !ok {
					r.firstEntry[e.Focus.Bundle] = t
				}
			}
		}
	}
}

func (h feedbackHistory) complete(id uint64, raw []byte, d resourceDecision, ready int64) {
	var report struct {
		Scene      sceneForecast `json:"scene"`
		Considered *string       `json:"considered_target"`
		Reason     string        `json:"reason"`
	}
	// Older servers don't return considered_target. Never infer it from their prose.
	if json.Unmarshal(raw, &report) != nil || report.Considered == nil || report.Scene.Task == "" {
		return
	}
	for i := range h {
		r := &h[i]
		if r.id != id {
			continue
		}
		r.ready = ready
		r.status = d.Status
		r.afterReply = map[string]int64{}
		for b, t := range r.firstEntry {
			if t > ready {
				r.afterReply[b] = t
			}
		}
		r.scene, r.action, r.target, r.reason = report.Scene, d.Action, *report.Considered, report.Reason
		return
	}
}

func (r forecastRound) snapshot(now int64) *predictionFeedback {
	f := resourceFeedback{Action: r.action, Target: r.target, Reason: r.reason, Window: feedbackWindowMS, Elapsed: now - r.ready}
	if r.status != "not_executed" {
		f.Status = r.status
	}
	for _, b := range r.candidates {
		at, ok := r.afterReply[b]
		dt := at - r.ready
		if ok && dt > 0 && dt <= min(feedbackWindowMS, f.Elapsed) && (f.ObservedReturn == nil || dt < f.ObservedReturn.Offset) {
			f.ObservedReturn = &candidateReturn{b, dt}
		}
	}
	t, seen := r.firstEntry[r.target]
	switch {
	case r.target == "":
		f.Outcome = "no_target"
	case seen && t <= r.ready+feedbackWindowMS:
		offset := t - r.ready
		f.ReturnOffset = &offset
		if offset <= 0 {
			f.Outcome = "before_reply"
		} else {
			f.Outcome = "returned_in_window"
		}
	case r.gap:
		f.Outcome = "unknown_gap"
	case f.Elapsed < feedbackWindowMS:
		f.Outcome = "pending"
	default:
		f.Outcome = "not_observed_in_window"
	}
	return &predictionFeedback{r.id, r.scene, f}
}
