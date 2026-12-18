package agent

import (
	"reflect"
	"strings"
	"testing"
)

func TestPromptQuestionIsTheDialogAboveItsOptions(t *testing.T) {
	dashes := strings.Repeat("╌", 80)
	for _, tc := range []struct {
		agent, fixture string
		want           []string
	}{
		{"claude", "claude_permission", []string{" Bash command", " Create empty file recorded-2", dashes, " touch recorded-2", dashes, " Do you want to proceed?"}},
		{"claude", "claude_permission2", []string{" Bash command", " Create an empty file named other-file", dashes, " touch other-file", dashes, " Do you want to proceed?"}},
		// Codex draws no rule, so its dialog starts at the top of the screen.
		{"codex", "codex_permission", []string{
			"› Run exactly: touch rex-agents-e2e-block. Request escalated permissions so I", "  can approve it.",
			"    ▸ Running touch rex-agents-e2e-block", "  Would you like to run the following command?", "  Environment: local",
			"  Reason: Do you want to approve creating rex-agents-e2e-block?", "  $ touch rex-agents-e2e-block",
		}},
	} {
		s, rec := dialog(t, tc.fixture)
		p, ok := adapter(t, tc.agent).Prompt(rec, s)
		if !ok {
			t.Fatalf("%s: no prompt", tc.fixture)
		}
		if !reflect.DeepEqual(p.Question, tc.want) {
			t.Errorf("%s: question %#v", tc.fixture, p.Question)
		}
	}
}
