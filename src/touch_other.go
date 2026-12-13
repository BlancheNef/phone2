//go:build !linux

package main

import "os"

func openTouch(string) (*os.File, error) { return nil, os.ErrInvalid }
