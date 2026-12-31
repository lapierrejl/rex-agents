package rex

import (
	"strconv"
	"strings"

	"github.com/lapierrejl/rex-agents/internal/backend"
)

// ParseVT turns `rex capture --format=vt` output into a Screen. Rex draws
// spaces as cursor-forward (ESC[nC), colours as SGR and links as OSC 8, so
// those are interpreted and everything else is dropped. Only faint (SGR 2)
// and the foreground colour are tracked as styles: they tell a prompt's
// suggestion or placeholder from typed text.
func ParseVT(s string) backend.Screen {
	var lines []backend.Line
	var cur backend.Line
	col := 0
	st := style{}
	rs := []rune(s)
	flush := func() {
		for len(cur) > 0 && cur[len(cur)-1].Rune == ' ' {
			cur = cur[:len(cur)-1]
		}
		lines = append(lines, cur)
		cur, col = nil, 0
	}
	put := func(c backend.Cell) {
		for len(cur) < col {
			cur = append(cur, backend.Cell{Rune: ' '})
		}
		if col < len(cur) {
			cur[col] = c
		} else {
			cur = append(cur, c)
		}
		col++
	}
	for i := 0; i < len(rs); i++ {
		switch r := rs[i]; r {
		case '\n':
			flush()
		case '\r':
			col = 0
		case 0x1b:
			if i+1 >= len(rs) {
				break
			}
			switch rs[i+1] {
			case '[':
				j := i + 2
				for j < len(rs) && (rs[j] < 0x40 || rs[j] > 0x7e) {
					j++
				}
				if j >= len(rs) {
					i = len(rs)
					break
				}
				params := string(rs[i+2 : j])
				switch rs[j] {
				case 'm':
					st = sgr(params, st)
				case 'C': // cursor forward: Rex draws its spaces this way
					col += count(params)
				case 'X': // erase characters from the cursor, which does not move
					for i, n := 0, count(params); i < n && col+i < len(cur); i++ {
						cur[col+i] = backend.Cell{Rune: ' '}
					}
				}
				i = j
			case ']':
				j := i + 2
				for j < len(rs) && rs[j] != 0x07 && !(rs[j] == 0x1b && j+1 < len(rs) && rs[j+1] == '\\') {
					j++
				}
				if j < len(rs) && rs[j] == 0x1b {
					j++
				}
				i = j
			default:
				i++
			}
		default:
			if r == 0xa0 {
				// Claude draws a no-break space after its ❯; screen rules are
				// written with a plain one.
				r = ' '
			}
			if r >= ' ' && (r < 0x80 || r > 0x9f) {
				put(backend.Cell{Rune: r, Dim: st.dim, Fg: st.fg})
			}
		}
	}
	if len(cur) > 0 {
		flush()
	}
	return backend.Screen{Lines: lines}
}

// count is a CSI numeric parameter, which defaults to 1.
func count(params string) int {
	n, err := strconv.Atoi(params)
	if err != nil || n < 1 {
		return 1
	}
	return n
}

type style struct {
	dim bool
	fg  string
}

// sgr applies one SGR parameter list to the style. The arguments of the
// extended colours (38/48/58;5;n and ;2;r;g;b, or their colon forms) are
// consumed so their numbers do not read as styles; only the foreground (38) is
// kept, as "r,g,b" or the palette number. The eight plain colours and their
// bright forms are palette numbers 0-15.
func sgr(params string, st style) style {
	if params == "" {
		return style{}
	}
	ps := strings.Split(params, ";")
	for i := 0; i < len(ps); i++ {
		if strings.Contains(ps[i], ":") {
			if fg, ok := colonColour(ps[i]); ok {
				st.fg = fg
			}
			continue
		}
		switch n, _ := strconv.Atoi(ps[i]); {
		case ps[i] == "" || ps[i] == "0":
			st = style{}
		case n == 2:
			st.dim = true
		case n == 22:
			st.dim = false
		case n == 39:
			st.fg = ""
		case n >= 30 && n <= 37:
			st.fg = strconv.Itoa(n - 30)
		case n >= 90 && n <= 97:
			st.fg = strconv.Itoa(n - 90 + 8)
		case n == 38 || n == 48 || n == 58:
			if i+1 < len(ps) {
				switch {
				case ps[i+1] == "5" && i+2 < len(ps):
					if n == 38 {
						st.fg = ps[i+2]
					}
					i += 2
				case ps[i+1] == "2" && i+4 < len(ps):
					if n == 38 {
						st.fg = strings.Join(ps[i+2:i+5], ",")
					}
					i += 4
				}
			}
		}
	}
	return st
}

// colonColour reads the colon form of a foreground colour: 38:5:n, 38:2:r:g:b
// or 38:2::r:g:b (an empty colour-space id). Anything else, including the
// colon forms of other attributes such as 4:3, is not a foreground colour.
func colonColour(tok string) (string, bool) {
	f := strings.Split(tok, ":")
	switch {
	case f[0] != "38" || len(f) < 3:
		return "", false
	case f[1] == "5":
		return f[2], true
	case f[1] == "2" && len(f) >= 5:
		return strings.Join(f[len(f)-3:], ","), true
	}
	return "", false
}
