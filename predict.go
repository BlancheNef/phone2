package main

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
)

type predictionSender struct {
	url     string
	client  *http.Client
	build   func(context.Context, string, []string, *pageTransition) ([]byte, error)
	nextID  uint64 // 只由 watch 的采样协程递增。
	pending sync.WaitGroup
}

func newPredictionSender(url string) *predictionSender {
	return &predictionSender{
		url: url,
		// 在线路径串行调用两个 Agent，HTTP 等待期限独立于 5 秒采样期限。
		client: &http.Client{Timeout: 75 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
		build: buildPrediction,
	}
}

func (s *predictionSender) submit(ctx context.Context, foreground string, recent []string, page *pageTransition) {
	s.nextID++
	id := s.nextID
	// 页面摘要已按本次停留生成，近期应用切片则会在下一次切换时原地更新。
	apps := slices.Clone(recent)
	s.pending.Go(func() {
		body, err := s.build(ctx, foreground, apps, page)
		if err != nil {
			report("predict_preview_error", "id=%d %v", id, err)
			return
		}
		if s.url == "" {
			fmt.Println(string(body))
			return
		}
		// 一次写出编号和原始请求，方便与可能乱序的云端回复配对。
		report("predict_request", "id=%d trigger=%s bundle=%s\n%s", id, page.Trigger, foreground, body)
		start := time.Now()
		result, err := s.post(ctx, body)
		if err != nil {
			report("predict_error", "id=%d elapsed_ms=%d %v", id, time.Since(start).Milliseconds(), err)
			return
		}
		report("predict_result", "id=%d elapsed_ms=%d %s", id, time.Since(start).Milliseconds(), result)
	})
}

func (s *predictionSender) post(ctx context.Context, body []byte) ([]byte, error) {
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
