package service

import "os"

// New returns the LaunchAgent manager.
func New(s Spec, home string) (Manager, error) {
	return newLaunchd(s, home, os.Getuid(), ExecRunner{}), nil
}
