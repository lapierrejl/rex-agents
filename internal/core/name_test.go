package core

import "testing"

func TestAgentName(t *testing.T) {
	for _, tc := range []struct {
		name, label, process, title, tab, want string
	}{
		{"a label names it", "rex-agents", "claude", "✳ Fix it", "agents", "rex-agents"},
		{"a shell takes its title", "shell", "zsh", "make test", "agents", "make test"},
		{"the program's name is generic", "claude", "claude", "⠂ Refactor", "agents", "Refactor"},
		{"a generic label with no title takes the tab", "shell", "zsh", "", "agents", "agents"},
		{"a title that is only a glyph", "shell", "zsh", "✳ ", "agents", "agents"},
		{"a title that only names the program", "shell", "claude", "✳ Claude Code", "agents", "agents"},
		{"a title that only names a harness", "shell", "node", "Claude Code", "agents", "agents"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := AgentName(tc.label, tc.process, tc.title, tc.tab, "claude-code"); got != tc.want {
				t.Errorf("%q, want %q", got, tc.want)
			}
		})
	}
}

func TestBareTitle(t *testing.T) {
	for in, want := range map[string]string{
		"✳ Fix it": "Fix it", "⠂ Fix it": "Fix it", "◐ Fix it": "Fix it", "● Fix it": "Fix it", "✖ Fix it": "Fix it", "Fix it": "Fix it", "": "",
	} {
		if got := BareTitle(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestDoing(t *testing.T) {
	for in, want := range map[string]string{
		"Opened PR #31":             "Opened PR #31",
		"Opened PR ⏎ more":          "Opened PR",
		"  spaced  ":                "spaced",
		"Done":                      "",
		"Working":                   "",
		"Allow Bash?":               "",
		"Allow Bash? ⏎ ls":          "",
		"Allow to run the tests?":   "Allow to run the tests?",
		"Allow ?":                   "Allow ?",
		"":                          "",
		"Done ⏎ the build is green": "",
		"Working on the build ⏎ x":  "Working on the build",
	} {
		if got := Doing(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
