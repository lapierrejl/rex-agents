package rex

import (
	"os"
	"strings"
	"testing"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestParseVTDimVersusTyped(t *testing.T) {
	s := ParseVT(fixture(t, "cap_dim.vt"))
	plain, dim := s.Lines[0].Split()
	if plain != " typed" || dim != "dim suggestion" {
		t.Fatalf("plain %q dim %q", plain, dim)
	}
}

func TestParseVTExtendedColourIsNotFaint(t *testing.T) {
	// 38;2;r;g;2 would read as faint if the colour arguments were not skipped.
	s := ParseVT("\x1b[38;2;10;20;2mhi\x1b[0m\r\n")
	if _, dim := s.Lines[0].Split(); dim != "" {
		t.Fatalf("dim = %q", dim)
	}
}

func TestParseVTCursorForwardMakesSpaces(t *testing.T) {
	s := ParseVT("a\x1b[3Cb\r\n\x1b]8;id=x;https://e.test\x1b\\link\x1b]8;;\x1b\\\r\n")
	if got := s.Lines[0].String(); got != "a   b" {
		t.Fatalf("%q", got)
	}
	if got := s.Lines[1].String(); got != "link" {
		t.Fatalf("%q", got)
	}
}

func TestParseVTRealClaudeScreens(t *testing.T) {
	ready := ParseVT(fixture(t, "claude_ready.vt"))
	var found bool
	for _, l := range ready.Lines {
		if strings.HasPrefix(l.String(), "❯ ") {
			plain, dim := l.Split()
			found = plain == "❯ " && strings.HasPrefix(dim, "Try ")
		}
	}
	if !found {
		t.Fatalf("no dim suggestion on the prompt line:\n%s", ready.Text())
	}
	trust := ParseVT(fixture(t, "claude_trust.vt")).Text()
	if !strings.Contains(trust, "Yes, I trust this folder") || !strings.Contains(trust, "No, exit") {
		t.Fatalf("trust dialog not readable:\n%s", trust)
	}
}

func TestParseVTEraseCharactersBlanksWhatIsThere(t *testing.T) {
	// A row can end with ESC[65X ESC[65C: erase, then move.
	s := ParseVT("ab\r\x1b[2Xcd\r\n" + "x\x1b[65X\x1b[65Cy\r\n")
	if got := s.Lines[0].String(); got != "cd" {
		t.Fatalf("%q", got)
	}
	if got := s.Lines[1].String(); got != "x"+strings.Repeat(" ", 65)+"y" {
		t.Fatalf("%q", got)
	}
	// Erasing already-written cells blanks them without moving the cursor.
	if got := ParseVT("abcd\r\x1b[2Xz\r\n").Lines[0].String(); got != "z cd" {
		t.Fatalf("%q", got)
	}
}

func TestParseVTSGR22EndsFaint(t *testing.T) {
	plain, dim := ParseVT("\x1b[2mfaint\x1b[22mnormal\r\n").Lines[0].Split()
	if plain != "normal" || dim != "faint" {
		t.Fatalf("plain %q dim %q", plain, dim)
	}
	// 22 inside a longer list, and 0 inside one, both end it.
	plain, dim = ParseVT("\x1b[1;2mA\x1b[1;22mB\x1b[2mC\x1b[1;0mD\r\n").Lines[0].Split()
	if plain != "BD" || dim != "AC" {
		t.Fatalf("plain %q dim %q", plain, dim)
	}
}

func TestParseVTForegroundColours(t *testing.T) {
	for name, tc := range map[string]struct{ sgr, want string }{
		"truecolour":              {"38;2;124;124;124", "124,124,124"},
		"palette":                 {"38;5;254", "254"},
		"plain red":               {"31", "1"},
		"plain white":             {"37", "7"},
		"bright black":            {"90", "8"},
		"bright white":            {"97", "15"},
		"colon truecolour":        {"38:2:1:2:3", "1,2,3"},
		"colon with colour space": {"38:2::10:20:30", "10,20,30"},
		"colon palette":           {"38:5:200", "200"},
		"default":                 {"31;39", ""},
		"background is not fg":    {"41", ""},
		"bright background":       {"101", ""},
		"extended background":     {"48;2;9;9;9", ""},
		"colon background":        {"48:2::9:9:9", ""},
		"underline style":         {"4:3", ""},
		"faint then colour":       {"2;38;5;7", "7"},
	} {
		t.Run(name, func(t *testing.T) {
			c := ParseVT("\x1b[" + tc.sgr + "mx\x1b[0m\r\n").Lines[0][0]
			if c.Fg != tc.want {
				t.Errorf("SGR %s: Fg %q, want %q", tc.sgr, c.Fg, tc.want)
			}
			if c.Dim != (tc.sgr == "2;38;5;7") {
				t.Errorf("SGR %s: Dim %v", tc.sgr, c.Dim)
			}
		})
	}
	if c := ParseVT("\x1b[38;2;1;2;3mx\x1b[0my\r\n").Lines[0][1]; c.Fg != "" {
		t.Errorf("a reset must clear the colour: %q", c.Fg)
	}
}

func TestParseVTDropsC1Controls(t *testing.T) {
	got := ParseVT("a\u0080b\u009b2Jc\u009fd\u00a0e").Text()
	if want := "ab2Jcd e"; got != want {
		t.Fatalf("%q, want %q", got, want)
	}
}
