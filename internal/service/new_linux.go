package service

// New returns the systemd user-unit manager.
func New(s Spec, home string) (Manager, error) {
	return newSystemd(s, home, ExecRunner{}), nil
}
