//go:build unix

package file

import (
	"context"
	"path/filepath"
	"slices"
)

const (
	tabsFile = "tabs.json"
	maxTabs  = 200
)

type tabsDoc struct {
	Version int       `json:"version"`
	Tabs    []tabJSON `json:"tabs"`
}

type tabJSON struct {
	Session string `json:"session"`
	Label   string `json:"label"`
	Tab     string `json:"tab"`
}

// Tabs is tabs.json in the state dir: the id each labelled tab last had. It
// keeps the newest maxTabs, since nothing says when a session is gone.
type Tabs struct{ s *Store }

func (s *Store) Tabs() *Tabs { return &Tabs{s} }

func (t *Tabs) path() string { return filepath.Join(t.s.o.Dir, tabsFile) }

// Tab is the id last set for the label in the session, "" when there is none.
func (t *Tabs) Tab(_ context.Context, session, label string) (string, error) {
	var d tabsDoc
	if _, err := load(t.path(), &d); err != nil {
		return "", err
	}
	for _, x := range d.Tabs {
		if x.Session == session && x.Label == label {
			return x.Tab, nil
		}
	}
	return "", nil
}

func (t *Tabs) SetTab(ctx context.Context, session, label, id string) error {
	return t.s.rootLocked(ctx, func() error {
		var d tabsDoc
		if _, err := load(t.path(), &d); err != nil {
			return err
		}
		d.Version = Version
		d.Tabs = slices.DeleteFunc(d.Tabs, func(x tabJSON) bool { return x.Session == session && x.Label == label })
		d.Tabs = append(d.Tabs, tabJSON{session, label, id})
		d.Tabs = d.Tabs[max(0, len(d.Tabs)-maxTabs):]
		return save(t.path(), d)
	})
}
