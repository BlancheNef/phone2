package predict

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/BlancheNef/phone2/src/action"
	"github.com/BlancheNef/phone2/src/internal/record"
	"github.com/BlancheNef/phone2/src/observe"
)

type executor struct {
	dir         string
	apps, kills []string
	busy        sync.Map
	focus       func(context.Context) (observe.Foreground, error)
	run         func(context.Context, string, string, string, func(context.Context) error, func(string)) (string, error)
}

// EnableExecution is opt-in for watch. Real actions require the local experiment tunnel.
func (s *Sender) EnableExecution(apps, kills, dir string) error {
	u, err := url.Parse(s.url)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Path != "/predict" || !filepath.IsAbs(dir) {
		return errors.New("execution requires a loopback prediction endpoint and absolute action directory")
	}
	e := &executor{dir: dir, apps: strings.Split(apps, ","), focus: observe.CurrentForeground, run: action.RunObserved}
	if kills != "" {
		e.kills = strings.Split(kills, ",")
	}
	for _, app := range append(slices.Clone(e.apps), e.kills...) {
		if app == "*" && apps == "*" {
			continue
		}
		if !observe.ValidBundle(app) || !permitted(e.apps, app) || strings.HasPrefix(app, "com.ohos.") {
			return errors.New("invalid execution scope")
		}
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	s.executor = e
	build := s.build
	s.build = func(ctx context.Context, p Request) ([]byte, error) {
		raw, err := build(ctx, p)
		if err != nil {
			return nil, err
		}
		var sent Request
		if err = json.Unmarshal(raw, &sent); err != nil {
			return nil, err
		}
		sent.KillCandidates = slices.DeleteFunc(sent.KillCandidates, func(b string) bool { return !permitted(e.kills, b) })
		return sent.Encode()
	}
	return nil
}

func permitted(scope []string, target string) bool {
	return observe.ValidBundle(target) && (slices.Contains(scope, target) || len(scope) == 1 && scope[0] == "*")
}

func (s *Sender) updateStatus(visit uint64, status string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.last != nil && s.last.ForVisit == visit {
		// Older requests may still be encoding the previous immutable snapshot.
		next := *s.last
		next.Status = status
		s.last = &next
	}
	for i := range s.feedback {
		if s.feedback[i].id == visit {
			s.feedback[i].status = status
		}
	}
}

func (s *Sender) stale(visit uint64, target string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.feedback) == 0 {
		return "stale_visit"
	}
	r := s.feedback[len(s.feedback)-1]
	if r.id != visit {
		return "stale_visit"
	}
	if _, seen := r.firstEntry[target]; seen {
		return "returned_too_late"
	}
	return ""
}

func (s *Sender) execute(ctx context.Context, id, visit uint64, body, reply []byte) {
	e := s.executor
	var p Request
	var d resourceDecision
	if json.Unmarshal(body, &p) != nil || json.Unmarshal(reply, &d) != nil {
		return
	}
	target := d.Target
	log := func(event, status, result string) {
		if event == "decision" {
			s.updateStatus(visit, status)
		}
		data, _ := json.Marshal(map[string]any{"time": time.Now().UTC().Format(time.RFC3339Nano), "id": id, "visit": visit,
			"event": event, "action": d.Action, "target": target, "execution_status": status, "result": result})
		record.Report("action_result", "%s", data)
	}
	skip := func(reason string) { log("decision", "skipped", reason) }
	if d.Action == "none" {
		log("decision", "not_executed", "none")
		return
	}
	if !permitted(e.apps, target) || !slices.Contains(p.Installed, target) || target == p.Current.Bundle ||
		p.Current.ID != visit ||
		(d.Action == "retain" && !slices.Contains(p.Recent, target)) ||
		(d.Action == "kill" && (!permitted(e.kills, target) || !slices.Contains(p.KillCandidates, target))) {
		skip("outside_scope")
		return
	}
	if _, busy := e.busy.LoadOrStore(target, true); busy {
		skip("already_active")
		return
	}
	defer e.busy.Delete(target)
	child, cancel := context.WithTimeout(ctx, action.RetainDuration+5*time.Second)
	defer cancel()
	stop := errors.New("skip")
	reason := ""
	check := func(ctx context.Context) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if why := s.stale(visit, target); why != "" {
			reason = why
			return stop
		}
		guard, done := context.WithTimeout(ctx, 5*time.Second)
		defer done()
		focus, err := e.focus(guard)
		if err != nil {
			return err
		}
		if focus.Bundle == target {
			reason = "returned_too_late"
			return stop
		}
		if focus.Bundle != p.Current.Bundle {
			reason = "foreground_changed"
			return stop
		}
		if why := s.stale(visit, target); why != "" {
			reason = why
			return stop
		}
		return guard.Err()
	}
	dir := filepath.Join(e.dir, target)
	if err := os.MkdirAll(dir, 0700); err != nil {
		log("decision", "failed", "lease_directory")
		return
	}
	issued := false
	err := check(child)
	var result string
	if err == nil && d.Action == "kill" && !action.Background(child, target) {
		skip("background_unconfirmed")
		return
	}
	if err == nil {
		result, err = e.run(child, d.Action, target, dir, check, func(detail string) {
			issued = true
			log("decision", "executed", detail)
		})
	}
	if issued {
		if err != nil {
			log("lease_end", "failed", "restore_error")
		} else {
			log("lease_end", "finished", "lease_closed")
		}
		return
	}
	switch {
	case errors.Is(err, stop):
		skip(reason)
	case err != nil:
		log("decision", "failed", "action_error")
	case strings.HasPrefix(result, "hap_bytes_") || result == "force_stop_accepted":
		log("decision", "executed", result)
	default:
		skip(result)
	}
}
