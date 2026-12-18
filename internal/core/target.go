package core

import "strings"

// Target is a pane as a command names it. Host "" is this machine. Unknown is
// the host a local Query ends in, after its last @, when that names no machine.
type Target struct{ Host, Query, Unknown string }

// SplitHost splits q at its last @. ok is false when q has no @ or nothing
// follows it, and pane is then q whole.
func SplitHost(q string) (pane, host string, ok bool) {
	i := strings.LastIndexByte(q, '@')
	if i < 0 || i == len(q)-1 {
		return q, "", false
	}
	return q[:i], q[i+1:], true
}

// SenderName is how a sender is shown and replied to: its cleaned label, and
// for one on another machine "@" and the cleaned host. hostID is that
// machine's host id, "" when it is not known: a host that is its id is not
// cut, so it still names the machine when typed back.
func SenderName(label, host, hostID string, r Rules) string {
	name := cleanName(label, r.WakeNameLen)
	switch {
	case host == "":
		return name
	case host == hostID:
		return name + "@" + cleanName(host, len(host))
	}
	return name + "@" + cleanName(host, r.WakeNameLen)
}

// ValidName reports whether s is a name cleanName leaves unchanged: 1 to
// limit characters of [A-Za-z0-9._-].
func ValidName(s string, limit int) bool {
	return s != "" && cleanName(s, limit) == s
}
