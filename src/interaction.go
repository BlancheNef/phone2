package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// displayFrom 使用同一次窗口表，避免把触摸映射到不同显示区域。
// 本版仅对已验证的主屏全屏竖屏布局进行关联。
func displayFrom(lines []string) displayState {
	var state displayState
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) < 14 || fields[1] != "0" || fields[7] == "-1" {
			continue
		}
		name := strings.ToLower(fields[0])
		if strings.HasPrefix(name, "scbdesktop") {
			state.size.X, _ = strconv.Atoi(fields[12])
			state.size.Y, _ = strconv.Atoi(fields[13])
		}
		if strings.Contains(name, "screenlock") || strings.Contains(name, "keyboard") || strings.Contains(name, "inputmethod") {
			state.blocked = true
		}
	}
	return state
}

type interactionMode struct {
	local       bool
	apps        map[string]bool
	device      touchDevice
	focus       Foreground
	display     displayState
	cache       layoutCache
	input       chan gesture
	wake        chan struct{}
	cancel      context.CancelFunc
	done        chan error
	activeUntil time.Time
	waitingFor  Foreground
}

func newInteractionMode(apps []string, local bool) (*interactionMode, error) {
	if len(apps) == 0 {
		if local {
			return nil, errors.New("用法: observe interactions <允许观测的应用包名>...")
		}
		return nil, nil
	}
	m := &interactionMode{local: local, apps: map[string]bool{}, wake: make(chan struct{}, 1)}
	for _, app := range apps {
		app = strings.TrimSpace(app)
		if !bundleName.MatchString(app) || app == "com.ohos.sceneboard" || strings.Contains(strings.ToLower(app), "inputmethod") {
			return nil, errors.New("需要明确指定普通应用包名")
		}
		m.apps[app] = true
	}
	return m, nil
}

func (m *interactionMode) reset() {
	if m.cancel != nil {
		m.cancel()
		<-m.done
		m.cancel = nil
	}
	m.focus = Foreground{}
	m.cache = nil
	m.input = nil
	m.activeUntil = time.Time{}
	m.waitingFor = Foreground{}
}

func (m *interactionMode) start(ctx context.Context, f Foreground, d displayState) error {
	if m.cancel != nil {
		select {
		case err := <-m.done:
			m.cancel()
			m.cancel = nil
			m.reset()
			return fmt.Errorf("触摸流中断: %w", err)
		default:
			return nil
		}
	}
	if m.device.path == "" {
		dev, err := discoverTouch(ctx)
		if err != nil {
			return err
		}
		m.device = dev
	}
	file, err := openTouch(m.device.path)
	if err != nil {
		return err
	}
	// 生命周期跨采样，切 App、锁屏、采样失败和退出时同步关闭。
	reader, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.focus, m.display = f, d
	m.input = make(chan gesture, 64)
	m.done = make(chan error, 1)
	go func() {
		stop := context.AfterFunc(reader, func() { file.Close() })
		err := readGestures(reader, file, touchDecoder{span: m.device.span, screen: d.size}, m.input, m.wake)
		stop()
		file.Close()
		m.done <- err
	}()
	report("interaction_ready", "bundle=%s window=%s", f.Bundle, f.WindowID)
	return nil
}

func (m *interactionMode) drain(o *liveObserver, tree *ControlNode, at int64) {
	boundary := len(o.events)
	for m.input != nil {
		select {
		case g := <-m.input:
			if tree != nil && g.start >= at {
				o.observePage(tree, len(o.events) > boundary)
				tree = nil
			}
			x, age := m.cache.classify(g)
			o.events = append(o.events, observationEvent{kind: "interaction", focus: m.focus, at: time.UnixMilli(g.start), interaction: x})
			m.activeUntil = time.Now().Add(2 * time.Second)
			if m.local {
				report("interaction", "action=%s target=%s duration_ms=%d cache_ms=%d", x.Action, x.Target, g.end-g.start, age)
			}
		default:
			if tree != nil {
				o.observePage(tree, len(o.events) > boundary)
			}
			return
		}
	}
}

func (m *interactionMode) sample(ctx context.Context, o *liveObserver) error {
	var d displayState
	f, err := foregroundWithDisplay(ctx, &d)
	if err != nil {
		m.reset()
		return err
	}
	if m.cancel != nil && (m.focus != f || d != m.display) {
		m.reset()
	}
	o.updateFocus(f)
	if d.blocked || !m.apps[f.Bundle] || d.size.X <= 0 || d.size.Y < d.size.X {
		m.reset()
		if m.local || d.blocked {
			return nil
		}
		return o.sampleLayout(ctx, f)
	}
	tree, frame, err := readInspector(ctx, f, d.size)
	frame.at = time.Now().UnixMilli()
	if err != nil {
		m.reset()
		if errors.Is(err, errPrivateWindow) {
			return nil
		}
		if !m.local && ctx.Err() == nil {
			return o.sampleLayout(ctx, f)
		}
		return err
	}
	var latest displayState
	next, err := foregroundWithDisplay(ctx, &latest)
	if err != nil || next != f || latest != d {
		m.reset()
		if err == nil {
			o.updateFocus(next)
		}
		return err
	}
	// 冷启动首帧可能只是一个无控件的临时窗口。只等一轮，避免把空壳
	// 当作新应用唯一一次预测的当前页，也不无限等待纯展示页。
	if o.page == nil && len(frame.regions) == 0 && len(summarizePage(tree).containers) == 0 && m.waitingFor != f {
		m.waitingFor = f
		return nil
	}
	m.waitingFor = Foreground{}
	if err = m.start(ctx, f, d); err != nil {
		m.reset()
		if !m.local {
			o.updatePage(tree)
		}
		return err
	}
	m.cache.add(frame)
	m.drain(o, tree, frame.at)
	if inspectSample != nil {
		inspectSample(f, tree)
	}
	return nil
}

func (m *interactionMode) preview(v pageVisit) {
	if len(v.Activity.Sequence) > 0 {
		data, _ := json.Marshal(v.Activity.Sequence)
		report("interaction_sequence", "visit=%d bundle=%s sequence=%s", v.ID, v.Bundle, data)
	}
}
