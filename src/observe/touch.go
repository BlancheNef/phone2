package observe

import (
	"context"
	"encoding/binary"
	"errors"
	"image"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type touchDevice struct {
	path string
	span image.Point
}

// 只选择已验证过的实体指触设备。event 编号会变化，笔、指纹和键盘一律不打开。
func discoverTouch(ctx context.Context) (touchDevice, error) {
	dirs, _ := filepath.Glob("/sys/class/input/event*/device/name")
	for _, name := range dirs {
		b, err := os.ReadFile(name)
		if err != nil || strings.TrimSpace(string(b)) != "input_mt_wrapper" {
			continue
		}
		event := filepath.Base(filepath.Dir(filepath.Dir(name)))
		out, err := exec.CommandContext(ctx, "/bin/hidumper", "-s", "MultimodalInput", "-a", "-d").Output()
		if err != nil {
			return touchDevice{}, err
		}
		span := touchRange(string(out))
		if span.X > 0 && span.Y > 0 {
			return touchDevice{"/dev/input/" + event, span}, nil
		}
	}
	return touchDevice{}, errors.New("未找到已验证的触屏或坐标范围")
}

func touchRange(data string) image.Point {
	axis := regexp.MustCompile(`axisType:POSITION_([XY])\s*\| minimum:0\s*\| maximum:([0-9]+)`)
	var span image.Point
	active := false
	for _, line := range strings.Split(data, "\n") {
		if strings.Contains(line, "deviceName:") {
			active = strings.Contains(line, "deviceName:input_mt_wrapper |")
		}
		if !active {
			continue
		}
		m := axis.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		n, err := strconv.ParseInt(m[2], 10, 32)
		if err != nil || n <= 0 {
			continue
		}
		if m[1] == "X" {
			span.X = int(n) + 1
		} else {
			span.Y = int(n) + 1
		}
	}
	return span
}

// 当前手机为 arm64，input_event 为两个 64 位时间字段、type、code 和 value。
// 单指协议 A 每个同步帧可能包含多个接触点。多指和丢包都丢弃至本次手势结束。
type touchDecoder struct {
	span, screen              image.Point
	raw                       image.Point
	hasX, hasY, down, invalid bool
	contacts                  int
	g                         gesture
}

func (d *touchDecoder) decode(b []byte) (gesture, bool) {
	le := binary.LittleEndian
	ms := int64(le.Uint64(b))*1000 + int64(le.Uint64(b[8:]))/1000
	kind, code, v := le.Uint16(b[16:]), le.Uint16(b[18:]), int(int32(le.Uint32(b[20:])))
	switch kind {
	case 3: // EV_ABS
		switch code {
		case 53:
			d.raw.X, d.hasX = v, true
		case 54:
			d.raw.Y, d.hasY = v, true
		}
	case 1: // 仅处理 BTN_TOUCH
		if code != 330 {
			return gesture{}, false
		}
		if v == 1 {
			if !d.down {
				d.g.start = ms
			}
			d.down = true
		} else if v == 0 {
			g, ok := d.g, d.down && !d.invalid && d.g.end != 0 && ms >= d.g.start
			g.end = ms
			*d = touchDecoder{span: d.span, screen: d.screen}
			return g, ok
		}
	case 0:
		switch code {
		case 3:
			d.invalid = true // SYN_DROPPED
		case 2:
			d.contacts++
			if d.contacts > 1 {
				d.invalid = true
			}
		case 0:
			d.contacts = 0
			if d.down {
				if !d.hasX || !d.hasY || !d.raw.In(image.Rectangle{Max: d.span}) {
					d.invalid = true
					break
				}
				p := image.Pt(d.raw.X*d.screen.X/d.span.X, d.raw.Y*d.screen.Y/d.span.Y)
				if d.g.end == 0 {
					d.g.from = p
				}
				d.g.to, d.g.end = p, ms
			}
		}
	}
	return gesture{}, false
}

func readGestures(ctx context.Context, r io.Reader, d touchDecoder, out chan<- gesture, wake chan<- struct{}) error {
	var b [24]byte
	for {
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return err
		}
		if g, ok := d.decode(b[:]); ok {
			if age := time.Now().UnixMilli() - g.end; age < -100 || age > 2000 {
				continue
			}
			select {
			case out <- g:
			case <-ctx.Done():
				return ctx.Err()
			}
			select {
			case wake <- struct{}{}:
			default:
			}
		}
	}
}
