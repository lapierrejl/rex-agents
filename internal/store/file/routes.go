//go:build unix

package file

import (
	"context"
	"path/filepath"

	"github.com/lapierrejl/rex-agents/internal/remote"
)

const routesFile = "machines.json"

type routesDoc struct {
	Version  int                    `json:"version"`
	Machines []remote.CachedMachine `json:"machines"`
}

// Routes is machines.json in the state dir: what remote.Directory learned. It
// is replaced whole, so a reader sees the old or the new file, and losing it
// costs one read.
type Routes struct{ s *Store }

func (s *Store) Routes() remote.Routes { return &Routes{s} }

var _ remote.Routes = (*Routes)(nil)

func (r *Routes) path() string { return filepath.Join(r.s.o.Dir, routesFile) }

func (r *Routes) Load(context.Context) ([]remote.CachedMachine, error) {
	var d routesDoc
	if _, err := load(r.path(), &d); err != nil {
		return nil, err
	}
	return d.Machines, nil
}

func (r *Routes) Save(_ context.Context, machines []remote.CachedMachine) error {
	return save(r.path(), routesDoc{Version: Version, Machines: machines})
}
