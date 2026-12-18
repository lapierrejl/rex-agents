//go:build !darwin && !linux

package service

import (
	"errors"
	"runtime"
)

// New reports that this OS has no service manager here.
func New(Spec, string) (Manager, error) {
	return nil, errors.New("service install is not supported on " + runtime.GOOS)
}
