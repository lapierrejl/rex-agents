//go:build unix

package file

import (
	"context"
	"path/filepath"

	"github.com/lapierrejl/rex-agents/internal/store"
)

const watcherInfoFile = "watcher.json"

type watcherInfoDoc struct {
	Version        int    `json:"version"`
	ProgramVersion string `json:"program_version"`
	PID            int    `json:"pid"`
	ConfigFile     string `json:"config_file"`
	HostName       string `json:"host_name"`
}

// WatcherInfo is watcher.json in the state dir. It has one writer, the
// watcher holding the watcher lock, and save replaces it whole, so it takes
// no lock of its own.
type WatcherInfo struct{ s *Store }

func (s *Store) WatcherInfo() store.WatcherInfoStore { return &WatcherInfo{s} }

func (w *WatcherInfo) path() string { return filepath.Join(w.s.o.Dir, watcherInfoFile) }

func (w *WatcherInfo) Put(_ context.Context, i store.WatcherInfo) error {
	return save(w.path(), watcherInfoDoc{
		Version: Version, ProgramVersion: i.Version, PID: i.PID, ConfigFile: i.ConfigFile, HostName: i.HostName,
	})
}

func (w *WatcherInfo) Get(context.Context) (store.WatcherInfo, error) {
	var d watcherInfoDoc
	ok, err := load(w.path(), &d)
	if err != nil {
		return store.WatcherInfo{}, err
	}
	if !ok {
		return store.WatcherInfo{}, store.ErrNoWatcherInfo
	}
	return store.WatcherInfo{Version: d.ProgramVersion, PID: d.PID, ConfigFile: d.ConfigFile, HostName: d.HostName}, nil
}
