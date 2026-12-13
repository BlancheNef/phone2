package observe

import (
	"os"
	"syscall"
)

// O_NONBLOCK 让 Go 的 poller 可以在无输入时通过 Close 取消 Read。
func openTouch(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}
