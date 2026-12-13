//go:build !linux

package observe

import "os"

func openTouch(string) (*os.File, error) { return nil, os.ErrInvalid }
