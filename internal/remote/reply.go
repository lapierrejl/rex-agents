package remote

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

const replyVersion = 1

type replyLine struct {
	Version   int    `json:"rex_agents_reply"`
	Exit      int    `json:"exit"`
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	Truncated bool   `json:"truncated,omitempty"`
}

const replyPrefix = `{"rex_agents_reply":`

// EncodeReply is the one line `receive` prints, without its newline. Every
// byte is printable ASCII, so no terminal alters it on the way back. Output
// over limit bytes is cut, stderr kept first, and Truncated set.
func EncodeReply(r Reply, limit int) string {
	if len(r.Stdout)+len(r.Stderr) > limit {
		r.Stderr = cutUTF8(r.Stderr, limit)
		r.Stdout = cutUTF8(r.Stdout, limit-len(r.Stderr))
		r.Truncated = true
	}
	b, err := json.Marshal(replyLine{replyVersion, r.Exit, r.Stdout, r.Stderr, r.Truncated})
	if err != nil {
		panic(err) // strings, ints and a bool always marshal
	}
	var out strings.Builder
	for _, c := range string(b) {
		switch {
		case c < utf8.RuneSelf && c != 0x7f:
			out.WriteRune(c)
		case c > 0xffff:
			hi, lo := utf16.EncodeRune(c)
			fmt.Fprintf(&out, `\u%04x\u%04x`, hi, lo)
		default:
			fmt.Fprintf(&out, `\u%04x`, c)
		}
	}
	return out.String()
}

// cutUTF8 is the longest prefix of s within n bytes that splits no character.
func cutUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// DecodeReply finds the reply line in what the other machine's block showed.
// ok is false when there is none.
func DecodeReply(out string) (Reply, bool) {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, replyPrefix) {
			continue
		}
		var l replyLine
		if json.Unmarshal([]byte(line), &l) == nil && l.Version == replyVersion {
			return Reply{Exit: l.Exit, Stdout: l.Stdout, Stderr: l.Stderr, Truncated: l.Truncated}, true
		}
	}
	return Reply{}, false
}

// TryLater reports whether reply is the other machine's receive refusing
// this one until it can read this machine's host id: nothing ran, and the
// same call may be let in later.
func TryLater(reply Reply) bool {
	return reply.Exit != 0 && strings.Contains(reply.Stderr, ErrIDUnread.Error())
}
