package resource

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

type Memory struct {
	TotalMiB     int64   `json:"total_mib"`
	AvailableMiB int64   `json:"available_mib"`
	AvailablePct float64 `json:"available_pct"`
	Reclaim      *Window `json:"reclaim,omitempty"`
}

func ParseMemory(data string) (Memory, error) {
	var total, available int64 = -1, -1
	for line := range strings.Lines(data) {
		fields := strings.Fields(line)
		if len(fields) == 0 || (fields[0] != "MemTotal:" && fields[0] != "MemAvailable:") {
			continue
		}
		if len(fields) != 3 || fields[2] != "kB" {
			return Memory{}, fmt.Errorf("无效的内存字段 %q", line)
		}
		value, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			return Memory{}, err
		}
		if fields[0] == "MemTotal:" {
			total = value
		} else {
			available = value
		}
	}
	if total <= 0 || available < 0 || available > total {
		return Memory{}, fmt.Errorf("无效的内存快照: MemTotal=%d MemAvailable=%d", total, available)
	}
	return Memory{TotalMiB: total / 1024, AvailableMiB: available / 1024,
		AvailablePct: math.Round(1000*float64(available)/float64(total)) / 10}, nil
}
