//go:build !linux

package action

import "errors"

func lock(string) (func(), error) { return nil, errors.New("retain 需要 Linux 手机进程接口") }
