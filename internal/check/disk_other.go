//go:build !linux && !darwin

package check

import (
	"errors"
	"runtime"
)

func statfs(string) (diskUsage, error) {
	return diskUsage{}, errors.New("not supported on " + runtime.GOOS)
}
