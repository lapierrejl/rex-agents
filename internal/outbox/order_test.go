package outbox

import (
	"testing"

	"github.com/lapierrejl/rex-agents/internal/store"
)

func TestMustWait(t *testing.T) {
	one := []store.HeldMail{{ID: "m1"}}
	for name, tc := range map[string]struct {
		held  map[store.HeldFor][]store.HeldMail
		means map[string]string
		want  bool
	}{
		"nothing held":                    {nil, nil, false},
		"a named file meaning the id":     {map[store.HeldFor][]store.HeldMail{store.ForName("mac"): one}, map[string]string{"mac": "h-mac"}, true},
		"a named file meaning another":    {map[store.HeldFor][]store.HeldMail{store.ForName("pc"): one}, map[string]string{"pc": "h-pc"}, false},
		"a named file with no id now":     {map[store.HeldFor][]store.HeldMail{store.ForName("mac"): one}, map[string]string{}, false},
		"an empty named file":             {map[store.HeldFor][]store.HeldMail{store.ForName("mac"): nil}, map[string]string{"mac": "h-mac"}, false},
		"mail held by the id itself":      {map[store.HeldFor][]store.HeldMail{store.ForID("h-mac"): one}, map[string]string{}, false},
		"a by-id file whose id is a name": {map[store.HeldFor][]store.HeldMail{store.ForID("mac"): one}, map[string]string{"mac": "h-mac"}, false},
	} {
		if got := mustWait("h-mac", tc.held, tc.means); got != tc.want {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}
