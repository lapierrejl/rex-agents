package backend

import (
	"fmt"
	"strings"
)

// Match is the pane q names among panes: a full id, a label, or an id suffix,
// in that order of preference. A label or suffix that matches several is an error.
func Match(panes []PaneInfo, q string) (PaneRef, error) {
	for _, f := range []func(PaneInfo) bool{
		func(p PaneInfo) bool { return p.Ref.Pane == q },
		func(p PaneInfo) bool { return p.Label == q },
		func(p PaneInfo) bool { return q != "" && strings.HasSuffix(p.Ref.Pane, q) },
	} {
		var m []PaneInfo
		for _, p := range panes {
			if f(p) {
				m = append(m, p)
			}
		}
		switch len(m) {
		case 0:
		case 1:
			return m[0].Ref, nil
		default:
			names := make([]string, len(m))
			for i, p := range m {
				names[i] = p.Ref.Pane
			}
			return PaneRef{}, fmt.Errorf("%q is ambiguous: %s", q, strings.Join(names, ", "))
		}
	}
	return PaneRef{}, fmt.Errorf("%w: %q", ErrNoPane, q)
}

// IsFullID reports whether q has the form of a full pane id.
func IsFullID(q string) bool { return strings.HasPrefix(q, "block:") }
