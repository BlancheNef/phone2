package predict

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/BlancheNef/phone2/src/internal/record"
	"github.com/BlancheNef/phone2/src/observe"
)

type Sender struct {
	executor *executor
	url      string
	client   *http.Client
	build    func(context.Context, Request) ([]byte, error)
	nextID   uint64 // 只由 watch 的采样协程递增。
	pending  sync.WaitGroup
	mu       sync.Mutex
	last     *resourceDecision
	feedback feedbackHistory // protected by mu, discarded on watch restart
}

func NewSender(url string) *Sender {
	return &Sender{
		url: url,
		// 在线路径串行调用两个 Agent，HTTP 等待期限独立于 5 秒采样期限。
		client: &http.Client{Timeout: 75 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
		build: Build,
	}
}

func (s *Sender) Submit(ctx context.Context, request Request) {
	s.nextID++
	id := s.nextID
	s.Prepare(&request, time.Now().UnixMilli())
	s.pending.Go(func() {
		body, err := s.build(ctx, request)
		if err != nil {
			record.Report("predict_preview_error", "id=%d %v", id, err)
			return
		}
		if s.url == "" {
			fmt.Println(string(body))
			return
		}
		// 一次写出编号和原始请求，方便与可能乱序的云端回复配对。
		record.Report("predict_request", "id=%d visit=%d trigger=%s bundle=%s\n%s", id, request.Current.ID, request.Event.Type, request.Current.Bundle, body)
		start := time.Now()
		s.CaptureCandidates(request.Current.ID, body)
		result, err := s.Post(ctx, body)
		if err != nil {
			record.Report("predict_error", "id=%d elapsed_ms=%d %v", id, time.Since(start).Milliseconds(), err)
			return
		}
		if err := s.remember(request.Current.ID, result); err != nil {
			record.Report("predict_error", "id=%d %v", id, err)
			return
		}
		record.Report("predict_result", "id=%d elapsed_ms=%d %s", id, time.Since(start).Milliseconds(), result)
		if s.executor != nil {
			s.execute(ctx, id, request.Current.ID, body, result)
		}
	})
}

func (s *Sender) Prepare(p *Request, now int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p.LastDecision = s.last
	p.FeedbackWindowMS = feedbackWindowMS
	p.Feedback = s.feedback.start(*p, now)
}

func (s *Sender) remember(visitID uint64, result []byte) error {
	return s.RememberAt(visitID, result, time.Now().UnixMilli())
}

func (s *Sender) RememberAt(visitID uint64, result []byte, received int64) error {
	var decision resourceDecision
	if err := json.Unmarshal(result, &decision); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch decision.Action {
	case "kill":
		var permitted []string
		for _, round := range s.feedback {
			if round.id == visitID {
				permitted = round.killCandidates
				break
			}
		}
		if err := validateKill(result, decision.Target, permitted); err != nil {
			return err
		}
	case "retain", "prewarm":
		if decision.Target == "" {
			return fmt.Errorf("云端候选动作缺少目标")
		}
	case "none":
		if decision.Target != "" {
			return fmt.Errorf("none 动作带有目标")
		}
	default:
		return fmt.Errorf("未知云端动作 %q", decision.Action)
	}
	decision.ForVisit, decision.Status = visitID, "not_executed"
	if s.executor != nil && decision.Action != "none" {
		decision.Status = "pending"
	}
	s.feedback.complete(visitID, result, decision, received)
	if s.last == nil || visitID > s.last.ForVisit {
		s.last = &decision
	}
	return nil
}

// 先核对本次请求中允许的目标。真正执行前还要复核前台和进程。
func validateKill(raw []byte, target string, permitted []string) error {
	var reply struct {
		Considered string `json:"considered_target"`
	}
	if !slices.Contains(permitted, target) {
		return fmt.Errorf("kill 目标不在本次请求候选中")
	}
	if json.Unmarshal(raw, &reply) != nil || reply.Considered != target {
		return fmt.Errorf("kill 目标与反馈对象不一致")
	}
	return nil
}

func (s *Sender) Post(ctx context.Context, body []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	const maxResultBytes = 128 * 1024
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResultBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxResultBytes {
		return nil, fmt.Errorf("HTTP %d: 回复超过 %d 字节", resp.StatusCode, maxResultBytes)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d: %q", resp.StatusCode, data)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, data); err != nil || compact.Bytes()[0] != '{' {
		return nil, fmt.Errorf("HTTP 200: 回复应为 JSON 对象")
	}
	return compact.Bytes(), nil
}

func (s *Sender) Wait() { s.pending.Wait() }

// Sample advances prior predictions on the same timeline as the observer.
func (s *Sender) Sample(events []observe.Event, previous, now int64, gap bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.feedback.sample(events, previous, now, gap)
}
