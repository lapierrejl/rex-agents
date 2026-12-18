package agent

import (
	"fmt"
	"maps"
	"slices"

	"github.com/lapierrejl/rex-agents/internal/config"
)

// Registry maps a pane's reported app to its adapter.
type Registry struct {
	byName  map[string]*Adapter
	byApp   map[string]*Adapter
	generic *Adapter
}

// hookEvents are the harnesses this tool knows, each with the hook events
// that add context to a turn. Every built-in agent in config's defaults needs
// an entry: adding an agent means adding it here and there.
var hookEvents = map[string][]string{
	// Claude Code draws its prompt suggestion faint, and its hooks add context
	// through hookSpecificOutput on these events (code.claude.com/docs/en/hooks).
	"claude": {"UserPromptSubmit", "PostToolUse"},
	// Codex takes the same hookSpecificOutput shape on UserPromptSubmit and
	// PostToolUse (developers.openai.com/codex/hooks). Its trust dialog is a
	// blocked/permission record under the child id startup/trust; the screen
	// rule names it as a trust dialog rather than any other permission prompt.
	// Its input placeholder is drawn faint, like Claude's suggestion.
	"codex": {"UserPromptSubmit", "PostToolUse"},
	// omp has no hook that adds context to a turn, so it is woken at rest only.
	"omp": nil,
}

func NewRegistry(cfg config.Config) (*Registry, error) {
	r := &Registry{byName: map[string]*Adapter{}, byApp: map[string]*Adapter{}}
	set := settings(cfg)
	for _, n := range slices.Sorted(maps.Keys(cfg.Agents)) {
		hooks, ok := hookEvents[n]
		if !ok {
			return nil, fmt.Errorf("agents.%s: no adapter for this harness", n)
		}
		a, err := build(n, cfg.Agents[n], set, hooks)
		if err != nil {
			return nil, err
		}
		r.byName[n] = a
		r.byApp[a.App()] = a
	}
	r.generic = newGeneric(set)
	return r, nil
}

func (r *Registry) ByName(name string) (*Adapter, bool) { a, ok := r.byName[name]; return a, ok }

// ForApp is the adapter for an OSC 7501 app name, or generic.
func (r *Registry) ForApp(app string) (a *Adapter, adapted bool) {
	if a, ok := r.byApp[app]; ok {
		return a, true
	}
	return r.generic, false
}

// Names are the configured harnesses, sorted.
func (r *Registry) Names() []string {
	return slices.Sorted(maps.Keys(r.byName))
}
