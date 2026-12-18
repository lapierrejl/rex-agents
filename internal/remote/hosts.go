package remote

import (
	"context"

	"github.com/lapierrejl/rex-agents/internal/backend"
)

// ListedHost is one entry of rex's host list.
type ListedHost struct {
	Label     string
	Endpoints []string
}

// Hosts is what this machine's rex knows of other machines.
type Hosts interface {
	// Listed is rex's host list.
	Listed(ctx context.Context) ([]ListedHost, error)
	// Identify is the ids the server reached as server gives; an empty server
	// is this machine's own. A server with no state directory gives no Host.
	Identify(ctx context.Context, server string) (backend.ServerID, error)
}

// Routes keeps what Directory learned, so a name is turned into an id once. It
// is a cache: losing it costs one read.
type Routes interface {
	Load(ctx context.Context) ([]CachedMachine, error)
	Save(ctx context.Context, machines []CachedMachine) error
}
