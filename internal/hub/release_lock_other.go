//go:build !windows && !linux && !darwin && !freebsd && !openbsd && !netbsd && !dragonfly

package hub

import "errors"

func tryReleaseUpdateLock(string) (func(), bool, error) {
	return nil, false, errors.New("automatic release installation is supported only on Windows")
}
