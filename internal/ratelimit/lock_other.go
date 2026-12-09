//go:build !(darwin || dragonfly || freebsd || linux || netbsd || openbsd || windows)

package ratelimit

import (
	"errors"
	"os"
)

var errUnsupported = errors.New("file locks are not supported on this platform")

// tryLock reports that locks are unavailable, so the limiter steps aside.
func tryLock(*os.File) (bool, error) { return false, errUnsupported }

func unlock(*os.File) error { return nil }
