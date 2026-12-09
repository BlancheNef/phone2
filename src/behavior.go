package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"time"

	"github.com/BlancheNef/phone2/src/action"
)

// Only observed app boundaries and structural page paths enter the offline history.
type departure struct {
	From, Page, To, ToPage string
	At                     int64
}

type habitJournal struct {
	dir        string
	sessions   [][]departure
	newSession bool
	added      int
	refreshing chan struct{}
}

func openJournal(dir string) (*habitJournal, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	j := &habitJournal{dir: dir, newSession: true, refreshing: make(chan struct{}, 1)}
	data, err := os.ReadFile(filepath.Join(dir, "sessions.json"))
	if err == nil {
		err = json.Unmarshal(data, &j.sessions)
	}
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	return j, nil
}

func savePrivate(dir, name string, data []byte) error {
	f, err := os.CreateTemp(dir, ".pending-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, name))
}

func (j *habitJournal) record(p predictionRequest, at time.Time) error {
	if p.Event.Type != "app_changed" || len(p.Trajectory) == 0 {
		return nil
	}
	last := p.Trajectory[len(p.Trajectory)-1]
	e := departure{From: last.Bundle, To: p.Current.Bundle, At: at.Unix()}
	if last.Page != nil {
		e.Page = last.Page.Path
	}
	if p.Current.Page != nil {
		e.ToPage = p.Current.Page.Path
	}
	if j.newSession || len(j.sessions) == 0 {
		j.sessions = append(j.sessions, nil)
		j.newSession = false
	}
	i := len(j.sessions) - 1
	j.sessions[i] = append(j.sessions[i], e)
	// Bound local storage and the offline HTTP body; trim oldest boundaries first.
	for {
		data, err := json.Marshal(j.sessions)
		if err != nil {
			return err
		}
		if len(data) <= 96*1024 {
			if err = savePrivate(j.dir, "sessions.json", data); err == nil {
				j.added++
			}
			return err
		}
		j.sessions[0] = j.sessions[0][1:]
		if len(j.sessions[0]) == 0 {
			j.sessions = j.sessions[1:]
		}
	}
}

func refreshRules(ctx context.Context, dir, endpoint string) error {
	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || path.Base(u.Path) != "predict" {
		return fmt.Errorf("需要配置 /predict 地址")
	}
	u = u.ResolveReference(&url.URL{Path: "behavior"})
	data, err := os.ReadFile(filepath.Join(dir, "sessions.json"))
	if err != nil {
		return err
	}
	body, err := json.Marshal(struct {
		Sessions json.RawMessage `json:"sessions"`
		Window   int             `json:"revisit_window_seconds"`
	}{data, int(action.RetainDuration / time.Second)})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", u.String(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{Timeout: 60 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("behavior HTTP %d", res.StatusCode)
	}
	const limit = 128 * 1024
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return err
	}
	var reply struct {
		Rules []json.RawMessage `json:"rules"`
	}
	if len(raw) > limit || json.Unmarshal(raw, &reply) != nil || reply.Rules == nil {
		return fmt.Errorf("无效的归纳回复")
	}
	raw, err = json.Marshal(reply.Rules)
	if err != nil {
		return err
	}
	return savePrivate(dir, "rules.json", raw)
}

func (j *habitJournal) maybeRefresh(ctx context.Context, endpoint string) {
	const batchSize = 24 // Refresh after a batch of new departures, outside the sampling loop.
	if j.added < batchSize || endpoint == "" {
		return
	}
	select {
	case j.refreshing <- struct{}{}:
	default:
		return
	}
	j.added = 0
	go func() {
		defer func() { <-j.refreshing }()
		if err := refreshRules(ctx, j.dir, endpoint); err != nil {
			report("behavior_error", "%v", err)
		}
	}()
}

func loadMatchingRules(dir string, p predictionRequest) ([]json.RawMessage, error) {
	if dir == "" || p.Event.Type != "app_changed" || len(p.Trajectory) == 0 {
		return nil, nil
	}
	data, err := os.ReadFile(filepath.Join(dir, "rules.json"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var rules, matches []json.RawMessage
	if err = json.Unmarshal(data, &rules); err != nil {
		return nil, err
	}
	for _, raw := range rules {
		var r struct {
			Target string
			To     string `json:"switched_to"`
			Page   string `json:"to_page"`
		}
		if err = json.Unmarshal(raw, &r); err != nil {
			return nil, err
		}
		if r.Target == p.Trajectory[len(p.Trajectory)-1].Bundle && r.To == p.Current.Bundle && (r.Page == "" || p.Current.Page != nil && r.Page == p.Current.Page.Path) {
			matches = append(matches, raw)
		}
	}
	return matches, nil
}

// Replay a v2 request with the same local retrieval as watch. No resource action is executed.
func replayPrediction(ctx context.Context, path string, out io.Writer) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	const limit = 128 * 1024
	body, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return err
	}
	var p predictionRequest
	if len(body) > limit || json.Unmarshal(body, &p) != nil || p.Version != 2 || len(p.Trajectory) == 0 {
		return fmt.Errorf("需要一份 v2 预测请求")
	}
	p.BehaviorRules, err = loadMatchingRules(os.Getenv("PHONE2_BEHAVIOR_DIR"), p)
	if err != nil {
		return err
	}
	body, err = p.encode()
	if err != nil {
		return err
	}
	endpoint := os.Getenv("PHONE2_PREDICT_URL")
	if endpoint == "" {
		_, err = fmt.Fprintln(out, string(body))
		return err
	}
	reply, err := newPredictionSender(endpoint).post(ctx, body)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, string(reply))
	return err
}
