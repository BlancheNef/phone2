package behavior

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
	"github.com/BlancheNef/phone2/src/internal/record"
	"github.com/BlancheNef/phone2/src/trajectory"
)

func Refresh(ctx context.Context, dir, endpoint string) error {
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
	return record.SavePrivate(dir, "rules.json", raw)
}

func (j *Journal) MaybeRefresh(ctx context.Context, endpoint string) {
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
		if err := Refresh(ctx, j.dir, endpoint); err != nil {
			record.Report("behavior_error", "%v", err)
		}
	}()
}

func MatchingRules(dir string, p trajectory.Snapshot) ([]json.RawMessage, error) {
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
