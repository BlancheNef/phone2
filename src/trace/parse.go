package trace

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
)

var validBundle = regexp.MustCompile(`^[A-Za-z0-9_]+(\.[A-Za-z0-9_]+)+$`)

var traceLine = regexp.MustCompile(`-(\d+)\s+(?:\(\s*[\d-]+\)\s+)?\[\d+\].*?\s(\d+\.\d+):\s+tracing_mark_write:\s+(.*)$`)
var chain = regexp.MustCompile(`H:\[([a-f0-9]+),`)

type launch struct {
	start  float64
	bundle string
	pid    int
}
type render struct {
	depth, pid             int
	begin, first, firstEnd string
	firstDepth             int
}

// Some builds give IconStart a new chain ID. Keep a second, conservative
// matcher for an isolated request with independently agreeing app evidence.
type evidence struct {
	starts, scb         []float64
	bundles             map[string]bool
	iconPIDs, lifecycle map[int]bool
	scene               string
}

func newEvidence() evidence {
	return evidence{bundles: map[string]bool{}, iconPIDs: map[int]bool{}, lifecycle: map[int]bool{}}
}

func (e *evidence) add(name string, pid int, ts float64) {
	if strings.Contains(name, "AbilityManagerService::StartAbility(") {
		if len(e.starts) == 0 || ts-e.starts[0] > 12 {
			*e = newEvidence()
		}
		e.starts = append(e.starts, ts)
	}
	if strings.Contains(name, "AbilityManagerService::StartUIAbilityBySCB(") {
		if len(e.starts) == 0 && (len(e.scb) == 0 || ts-e.scb[0] > 12) {
			// IconStart can precede the SCB service call. Without a primary
			// start require RenderService's later bundle notification.
			*e = newEvidence()
		}
		e.scb = append(e.scb, ts)
	}
	if len(e.starts) == 0 && len(e.scb) == 0 {
		return
	}
	if _, s, ok := strings.Cut(name, "IconStart "); ok {
		if validBundle.MatchString(s) {
			e.bundles[s] = true
		}
		if strings.HasPrefix(s, "pid ") {
			n, _ := strconv.Atoi(strings.TrimPrefix(s, "pid "))
			e.iconPIDs[n] = true
		}
	}
	if strings.Contains(name, "::HandleAbilityTransaction(") {
		e.lifecycle[pid] = true
	}
	if _, s, ok := strings.Cut(name, "RSJankStats::SetReportRsSceneJankStart receive notification: "); ok && validBundle.MatchString(s) {
		e.scene = s
	}
}

func (e evidence) finish(pid int, end float64, live bool) map[string]any {
	kind, method := "startup", "StartAbility"
	times := e.starts
	if len(times) == 0 {
		times = e.scb
		kind = "scb_startup"
		method = "StartUIAbilityBySCB"
	}
	if len(times) != 1 || end <= times[0] || end-times[0] > 12 || !e.lifecycle[pid] || e.scene == "" {
		return nil
	}
	if len(e.bundles) > 0 && (len(e.bundles) != 1 || !e.bundles[e.scene]) {
		return nil
	}
	if len(e.iconPIDs) > 0 && (len(e.iconPIDs) != 1 || !e.iconPIDs[pid]) {
		return nil
	}
	// A separate PID or bundle marker must agree with the render notification.
	if !e.iconPIDs[pid] {
		if !live {
			return nil
		} // 回放历史记录时，当前 /proc 不能证明当时的 PID 归属。
		raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
		if err != nil {
			return nil
		}
		actual, _, _ := bytes.Cut(raw, []byte{0})
		if string(actual) != e.scene {
			return nil
		}
	}
	return map[string]any{"event": kind, "bundle": e.scene, "pid": pid, "service": method,
		"match": "isolated_request_lifecycle_and_rs", "service_start_s": times[0], "render_end_s": end, "startup_ms": (end - times[0]) * 1000}
}

func Parse(r io.Reader, emit func(map[string]any) error) error {
	return parse(r, emit, false, nil)
}

func parse(r io.Reader, emit func(map[string]any) error, live bool, archive *os.File) error {
	// Save only timing markers, including unresolved frames. Drop unrelated, balanced
	// render subtrees and preserve the original kernel timestamps and thread IDs.
	write := func(line string) error {
		if archive == nil || line == "" {
			return nil
		}
		_, err := archive.WriteString(line + "\n")
		return err
	}
	starts := map[string]*launch{}
	frames := map[string]*render{}
	window := newEvidence()
	scan := bufio.NewScanner(r)
	scan.Buffer(make([]byte, 65536), 1024*1024)
	for scan.Scan() {
		b := scan.Bytes()
		if bytes.Contains(b, []byte("LOST")) && bytes.Contains(b, []byte("EVENTS")) {
			if err := write(string(b)); err != nil {
				return err
			}
			clear(starts)
			clear(frames)
			window = newEvidence()
			continue
		}
		if !bytes.Contains(b, []byte("tracing_mark_write:")) {
			continue
		}
		if !bytes.Contains(b, []byte("AbilityManagerService::Start")) && !bytes.Contains(b, []byte("HandleAbilityTransaction(")) && !bytes.Contains(b, []byte("IconStart ")) && !bytes.Contains(b, []byte("H:RenderFrame")) && !bytes.Contains(b, []byte("RSUniRender")) && !bytes.Contains(b, []byte("SetReportRsSceneJankStart")) && len(frames) == 0 {
			continue
		}
		m := traceLine.FindSubmatch(b)
		if m == nil {
			continue
		}
		tid := string(m[1])
		ts, _ := strconv.ParseFloat(string(m[2]), 64)
		p := strings.SplitN(string(m[3]), "|", 4)
		if len(p) < 2 {
			continue
		}
		if p[0] == "B" && len(p) > 2 {
			if archive != nil && (strings.Contains(p[2], "AbilityManagerService::StartAbility(") ||
				strings.Contains(p[2], "AbilityManagerService::StartUIAbilityBySCB(") ||
				strings.Contains(p[2], "HandleAbilityTransaction(") || strings.Contains(p[2], "IconStart ") ||
				strings.Contains(p[2], "SetReportRsSceneJankStart receive notification: ")) {
				if err := write(string(b)); err != nil {
					return err
				}
			}
			pid, _ := strconv.Atoi(p[1])
			window.add(p[2], pid, ts)
		}
		// On the render thread each RenderFrame starts a new frame. An
		// unbalanced child span must not swallow later frames on that TID.
		if p[0] == "B" && len(p) > 2 && p[2] == "H:RenderFrame" {
			if old := frames[tid]; old != nil && old.pid > 0 && archive != nil {
				// Preserve the marker for diagnosis without inventing an end.
				for _, line := range []string{old.begin, old.first, old.firstEnd} {
					if err := write(line); err != nil {
						return err
					}
				}
			}
			frames[tid] = &render{depth: 1}
			if archive != nil {
				frames[tid].begin = string(b)
			}
			continue
		}
		if fr := frames[tid]; fr != nil {
			if p[0] == "B" {
				fr.depth++
				if len(p) > 2 && strings.HasPrefix(p[2], "H:RSJankStats::ReportEventFirstFrame app pid ") {
					if archive != nil {
						fr.first, fr.firstDepth, fr.firstEnd = string(b), fr.depth, ""
					}
					fr.pid, _ = strconv.Atoi(strings.TrimPrefix(p[2], "H:RSJankStats::ReportEventFirstFrame app pid "))
				}
			}
			if p[0] == "E" {
				if archive != nil && fr.depth == fr.firstDepth && fr.firstEnd == "" {
					fr.firstEnd = string(b)
				}
				fr.depth--
				if fr.depth == 0 {
					delete(frames, tid)
					if fr.pid > 0 {
						if archive != nil {
							for _, line := range []string{fr.begin, fr.first, fr.firstEnd, string(b)} {
								if err := write(line); err != nil {
									return err
								}
							}
						}
						var matched *launch
						var key string
						for id, l := range starts {
							if ts <= l.start || ts-l.start > 12 {
								delete(starts, id)
								continue
							}
							if l.pid == fr.pid && l.bundle != "" {
								if matched != nil {
									matched = nil
									break
								}
								matched = l
								key = id
							}
						}
						if matched != nil {
							if err := emit(map[string]any{"event": "startup", "bundle": matched.bundle, "pid": fr.pid, "match": "chain_and_pid", "service": "StartAbility", "startup_ms": (ts - matched.start) * 1000, "service_start_s": matched.start, "render_end_s": ts}); err != nil {
								return err
							}
							delete(starts, key)
						} else if row := window.finish(fr.pid, ts, live); row != nil {
							if err := emit(row); err != nil {
								return err
							}
						} else {
							if err := emit(map[string]any{"event": "unmatched_first_frame", "pid": fr.pid, "primary_requests": len(window.starts),
								"scb_requests": len(window.scb), "icon_pids": len(window.iconPIDs), "lifecycle": window.lifecycle[fr.pid], "has_rs_bundle": window.scene != ""}); err != nil {
								return err
							}
						}
						window = newEvidence()
					}
				}
			}
			continue
		}
		if p[0] != "B" || len(p) < 3 {
			continue
		}
		name := p[2]
		id := chain.FindStringSubmatch(name)
		if id == nil {
			continue
		}
		if strings.Contains(name, "AbilityManagerService::StartAbility(") {
			for k, v := range starts {
				if ts-v.start > 12 {
					delete(starts, k)
				}
			}
			l := starts[id[1]]
			if l != nil {
				l.bundle = ""
				l.pid = -1
			} else {
				starts[id[1]] = &launch{start: ts}
			}
		} else if _, val, ok := strings.Cut(name, "#IconStart "); ok {
			l := starts[id[1]]
			if l == nil || l.pid < 0 {
				continue
			}
			if validBundle.MatchString(val) {
				l.bundle = val
			} else if strings.HasPrefix(val, "pid ") {
				l.pid, _ = strconv.Atoi(strings.TrimPrefix(val, "pid "))
			}
		}
	}
	return scan.Err()
}
