package main

import (
	"os"
	"strconv"
	"strings"
	"time"
)

// /proc/vmstat reports cumulative page counts. Only send differences over
// an observed interval. Neither counter measures stall time or app residency.
type reclaimWindow struct {
	WindowMS    int64  `json:"window_ms"`
	DirectScan  uint64 `json:"direct_scan_pages"`
	FileRefault uint64 `json:"file_refault_pages"`
}

type reclaimPoint struct {
	at            int64
	scan, refault uint64
}

const reclaimLookback = 10 * time.Second

type reclaimSampler struct{ points []reclaimPoint }

func (s *reclaimSampler) sample() *reclaimWindow {
	b, err := os.ReadFile("/proc/vmstat")
	if err != nil {
		s.points = nil
		return nil
	}
	return s.observe(time.Now().UnixMilli(), string(b))
}

func (s *reclaimSampler) observe(at int64, data string) *reclaimWindow {
	p := reclaimPoint{at: at}
	var scanOK, refaultOK bool
	for line := range strings.Lines(data) {
		f := strings.Fields(line)
		if len(f) != 2 || (f[0] != "pgscan_direct" && f[0] != "workingset_refault_file") {
			continue
		}
		n, err := strconv.ParseUint(f[1], 10, 64)
		if f[0] == "pgscan_direct" {
			p.scan, scanOK = n, err == nil
		} else {
			p.refault, refaultOK = n, err == nil
		}
	}
	if !scanOK || !refaultOK {
		s.points = nil
		return nil
	}
	if n := len(s.points); n > 0 {
		last := s.points[n-1]
		if at <= last.at || p.scan < last.scan || p.refault < last.refault {
			s.points = nil
		}
	}
	for len(s.points) > 0 && at-s.points[0].at > reclaimLookback.Milliseconds() {
		s.points = s.points[1:]
	}
	s.points = append(s.points, p)
	first := s.points[0]
	if first.at == at {
		return nil
	}
	return &reclaimWindow{WindowMS: at - first.at, DirectScan: p.scan - first.scan, FileRefault: p.refault - first.refault}
}
