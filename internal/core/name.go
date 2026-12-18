package core

import (
	"strings"
	"unicode"
)

// Break is where a hook joined the lines of an agent's message, which Rex
// keeps on one line.
const Break = " ⏎ "

// BareTitle is a pane title without the state glyph that Claude Code and the
// seat status line put in front of it.
func BareTitle(title string) string {
	if rest, ok := strings.CutPrefix(title, "✳ "); ok {
		return rest
	}
	if r := []rune(title); len(r) > 0 && (r[0] >= 0x2800 && r[0] <= 0x28FF || r[0] == '◐' || r[0] == '◑') {
		return strings.TrimPrefix(string(r[1:]), " ")
	}
	for _, g := range []string{"◉ ", "● ", "○ ", "✖ "} {
		if rest, ok := strings.CutPrefix(title, g); ok {
			return rest
		}
	}
	return title
}

// AgentName is what to call an agent: the pane's label, unless that is
// generic (shell, or the name of the program in the pane); then the pane's
// title without its glyph; else the tab's label. A title that only names a
// program, one of programs, counts as empty.
func AgentName(label, process, title, tab string, programs ...string) string {
	if label != "shell" && label != process {
		return label
	}
	title = BareTitle(title)
	if title = strings.TrimSpace(title); title == "" || namesProgram(title, append(programs, process)) {
		return tab
	}
	return title
}

func namesProgram(title string, programs []string) bool {
	for _, p := range programs {
		if p != "" && squash(title) == squash(p) {
			return true
		}
	}
	return false
}

// squash is s in lower case with only its letters and digits, so Claude Code
// and claude-code read the same.
func squash(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

// Doing is what an agent says it is doing: the first line of its message,
// blank for the filler a hook sends when it has no words (Done, Working,
// Allow TOOL?).
func Doing(msg string) string {
	first, _, _ := strings.Cut(msg, Break)
	first = strings.TrimSpace(first)
	if first == "Done" || first == "Working" {
		return ""
	}
	if tool, ok := strings.CutSuffix(strings.TrimPrefix(first, "Allow "), "?"); ok && strings.HasPrefix(first, "Allow ") && tool != "" && !strings.ContainsFunc(tool, unicode.IsSpace) {
		return ""
	}
	return first
}
