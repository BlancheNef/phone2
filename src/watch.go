package main

import (
	"context"
	"encoding/json"
	"os"
	"time"

	"github.com/BlancheNef/phone2/src/behavior"
	"github.com/BlancheNef/phone2/src/internal/record"
	"github.com/BlancheNef/phone2/src/observe"
	"github.com/BlancheNef/phone2/src/predict"
	"github.com/BlancheNef/phone2/src/resource"
	"github.com/BlancheNef/phone2/src/trajectory"
)

// Focus can change during dumpLayout. Its new tree may arrive one sample later.
type switchEvidence struct {
	lastFocus string
	confirmed bool
}

func (e *switchEvidence) see(event observe.Event, priorBundle string) {
	if event.Kind == "app_changed" {
		e.confirmed = priorBundle != "" && e.lastFocus == priorBundle
	}
}

func watch(ctx context.Context, observer *observe.Observer, local bool) {
	defer observer.Close()
	var summary trajectory.Summary
	var reclaim resource.Sampler
	if local {
		defer func() { preview(summary.Current()) }()
	}
	endpoint := os.Getenv("PHONE2_PREDICT_URL")
	sender := predict.NewSender(endpoint)
	if !local && os.Getenv("PHONE2_EXECUTE_APPS") != "" {
		if err := sender.EnableExecution(os.Getenv("PHONE2_EXECUTE_APPS"), os.Getenv("PHONE2_KILL_APPS"), os.Getenv("PHONE2_ACTION_DIR")); err != nil {
			record.Report("execution_config_error", "%v", err)
			return
		}
	}
	type journalEntry struct {
		p     trajectory.Snapshot
		at    time.Time
		split bool
	}
	var updates chan journalEntry
	split := true
	if dir := os.Getenv("PHONE2_BEHAVIOR_DIR"); dir != "" && !local {
		journal, err := behavior.Open(dir)
		if err != nil {
			record.Report("behavior_error", "%v", err)
		} else {
			updates = make(chan journalEntry, 16)
			done := make(chan struct{})
			go func() {
				defer close(done)
				for entry := range updates {
					if err := journal.Record(entry.p, entry.at, entry.split); err != nil {
						record.Report("behavior_error", "%v", err)
						continue
					}
					journal.MaybeRefresh(ctx, endpoint)
				}
			}()
			defer func() { close(updates); <-done }()
		}
	}
	defer sender.Wait()
	const sampleInterval = observe.SampleInterval
	const sampleTimeout = 5 * time.Second
	var previousEnd int64
	var evidence switchEvidence
	for ctx.Err() == nil {
		start := time.Now()
		// Wall time includes device suspend. A long gap can hide app returns.
		if previousEnd != 0 && time.Now().UnixMilli()-previousEnd > (sampleTimeout+sampleInterval).Milliseconds() {
			split = true
			evidence = switchEvidence{}
		}
		sampleCtx, cancel := context.WithTimeout(ctx, sampleTimeout)
		events, err := observer.Sample(sampleCtx)
		cancel()
		recentReclaim := reclaim.Sample()
		nowMS := time.Now().UnixMilli()
		lostCoverage := previousEnd != 0 && nowMS-previousEnd > (sampleInterval+sampleTimeout).Milliseconds()
		sender.Sample(events, previousEnd, nowMS, err != nil || lostCoverage)
		if err != nil {
			split = true
			evidence = switchEvidence{}
		}
		for _, event := range events {
			if local && (event.Kind == "app_changed" || event.Kind == "page_changed") {
				preview(summary.Current())
			}
			evidence.see(event, summary.Current().Bundle)
			if snapshot := summary.Accept(event); snapshot != nil && !local && ctx.Err() == nil {
				request := predict.NewRequest(*snapshot)
				request.Memory.Reclaim = recentReclaim
				sender.Submit(ctx, request)
				if updates != nil && err == nil && request.Event.Type == "app_changed" && evidence.confirmed {
					select {
					case updates <- journalEntry{*snapshot, summary.Started(), split}:
						split = false
					default:
						split = true
						record.Report("behavior_gap", "离线记录队列已满")
					}
				}
			}
		}

		// Attribute a failed sample to the last observed interval. It may have
		// contained a system overlay or a transition we could not observe.
		if err != nil {
			summary.SampleFailed()
		}
		previousEnd = time.Now().UnixMilli()
		if err == nil {
			evidence.lastFocus = observer.Bundle()
		}
		if err != nil && ctx.Err() == nil {
			record.Report("sample_error", "%v", err)
		}
		observer.Wait(ctx, start)
	}
}
func preview(v trajectory.Visit) {
	if len(v.Activity.Sequence) > 0 {
		data, _ := json.Marshal(v.Activity.Sequence)
		record.Report("interaction_sequence", "visit=%d bundle=%s sequence=%s", v.ID, v.Bundle, data)
	}
}
