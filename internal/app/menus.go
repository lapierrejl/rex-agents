package app

import (
	"context"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/config"
)

// Menus installs the agent menus the multiplexer shows.
type Menus struct {
	Config     config.Config
	File       backend.MenuFile
	LookPath   func(string) (string, error)
	Executable func() (string, error)
	Environ    func() []string
}

// Install writes the menus to run rex-agents as `service install` picks it,
// and returns the file written.
func (m Menus) Install(ctx context.Context) (string, error) {
	program, _, err := pickProgram("", m.LookPath, m.Executable)
	if err != nil {
		return "", err
	}
	rexBin, err := findRex(m.Config, m.LookPath)
	if err != nil {
		return "", err
	}
	return m.File.Install(ctx, program, rexBin, passedEnv(m.Environ()))
}
