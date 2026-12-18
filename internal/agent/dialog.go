package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/config"
)

// Option is one numbered choice of a dialog.
type Option struct {
	N     int    `json:"n"`
	Label string `json:"label"`
}

// Prompt is a dialog read off the screen. ID names exactly this dialog: it
// changes when the options or the text around them do, so a caller that was
// shown one prompt can tell whether the pane is still on it.
type Prompt struct {
	ID      string   `json:"id"`
	Options []Option `json:"options"`
	// Question is the dialog's lines above the options.
	Question []string `json:"question"`
}

// Dialog is a trust dialog read off the screen: ID names exactly this
// dialog, Keys accept it.
type Dialog struct {
	ID   string
	Keys []string
}

// Trust is the adapter's answer to a trust dialog, and only when the config
// accepts it (the policy is the user's, never built in). The screen alone is
// not enough: a permission prompt is blocked too, and the words of the trust
// dialog can sit in the conversation above it. So the record must identify
// the dialog (or be absent, for a harness that reports none), and the text
// must be inside the dialog's own region, below the last rule.
func (h *Adapter) Trust(rec *backend.StatusRecord, s backend.Screen) (Dialog, bool) {
	if h.dialogs.Trust != config.TrustAccept || len(h.dialogs.TrustKeys) == 0 {
		return Dialog{}, false
	}
	if h.screenBlocked(rec, s) != TrustPrompt || !h.isTrustRecord(rec) {
		return Dialog{}, false
	}
	region := strings.Join(regionLines(s, regionStart(s)), "\n")
	if !h.screens.TrustPrompt.MatchString(region) {
		return Dialog{}, false
	}
	sum := sha256.Sum256([]byte(region))
	return Dialog{ID: hex.EncodeToString(sum[:])[:12], Keys: append([]string(nil), h.dialogs.TrustKeys...)}, true
}

// isTrustRecord: each configured record rule matches, or, with none, the pane
// has no record.
func (h *Adapter) isTrustRecord(rec *backend.StatusRecord) bool {
	if h.trustMsg == nil && h.trustID == nil {
		return rec == nil
	}
	if rec == nil {
		return false
	}
	return (h.trustMsg == nil || h.trustMsg.MatchString(rec.Msg)) && (h.trustID == nil || h.trustID.MatchString(rec.ID))
}

// Prompt finds the last run of options numbered 1, 2, ... on the screen. A
// line that continues an option's label (indented, no number) joins it. rec is
// the pane's status record, nil when it has none.
func (h *Adapter) Prompt(rec *backend.StatusRecord, s backend.Screen) (Prompt, bool) {
	re := h.screens.OptionLine
	if re == nil {
		return Prompt{}, false
	}
	var best []Option
	var bestAt, bestEnd int
	var cur []Option
	var curAt int
	end := 0
	for i, l := range s.Lines {
		text := strings.TrimRight(l.String(), " ")
		if m := optionMatch(re, text); m != nil {
			if m.N == len(cur)+1 {
				if len(cur) == 0 {
					curAt = i
				}
				cur = append(cur, *m)
				end = i
				continue
			}
			if m.N == 1 {
				cur, curAt, end = []Option{*m}, i, i
				continue
			}
		} else if len(cur) > 0 && i == end+1 && h.screens.OptionContinue != nil && h.screens.OptionContinue.MatchString(text) {
			cur[len(cur)-1].Label += " " + strings.TrimSpace(text)
			end = i
			continue
		}
		if len(cur) >= 2 {
			best, bestAt, bestEnd = cur, curAt, end
		}
		cur = nil
	}
	if len(cur) >= 2 {
		best, bestAt, bestEnd = cur, curAt, end
	}
	if len(best) == 0 {
		return Prompt{}, false
	}
	question := regionLines(backend.Screen{Lines: s.Lines[:bestAt]}, min(regionStart(s), bestAt))
	if len(question) > h.PromptLines {
		question = question[len(question)-h.PromptLines:]
	}
	if question == nil {
		question = []string{}
	}
	return Prompt{ID: h.promptID(rec, s, bestAt, bestEnd), Options: best, Question: question}, true
}

func optionMatch(re *regexp.Regexp, line string) *Option {
	m := re.FindStringSubmatch(line)
	if len(m) < 3 {
		return nil
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return nil
	}
	return &Option{N: n, Label: m[2]}
}

// promptID hashes the whole dialog: the text above the options back to the
// last rule, and the options themselves with the cursor marker left out, so
// moving the cursor does not read as a new prompt. For an agent with a
// countdown (screens.prompt_countdown) the record's time takes the countdown's
// place: the screen can cut a long command off, so two prompts can look alike.
// With no time the countdown stays in.
func (h *Adapter) promptID(rec *backend.StatusRecord, s backend.Screen, first, last int) string {
	start := min(regionStart(s), first)
	var above, options strings.Builder
	for i := start; i <= last && i < len(s.Lines); i++ {
		t, into := strings.Join(strings.Fields(s.Lines[i].String()), " "), &above
		if i >= first {
			into = &options
			if m := h.screens.OptionLine.FindStringSubmatchIndex(s.Lines[i].String()); m != nil {
				t = strings.Join(strings.Fields(s.Lines[i].String()[m[2]:]), " ")
			}
		}
		if t != "" {
			fmt.Fprintln(into, t)
		}
	}
	text := above.String()
	if re := h.screens.PromptCountdown; re != nil && rec != nil && !rec.UpdatedAt.IsZero() {
		text = re.ReplaceAllString(text, "")
		text = rec.UpdatedAt.UTC().Format(time.RFC3339Nano) + "\n" + text
	}
	sum := sha256.Sum256([]byte(text + options.String()))
	return hex.EncodeToString(sum[:])[:12]
}

// AnswerKeys are the keys that choose option n of p.
func (h *Adapter) AnswerKeys(p Prompt, n int) ([]string, error) {
	found := false
	for _, o := range p.Options {
		found = found || o.N == n
	}
	if !found {
		return nil, fmt.Errorf("the prompt has no option %d", n)
	}
	if len(h.dialogs.OptionKeys) == 0 {
		return nil, fmt.Errorf("%s has no dialogs.option_keys", h.name)
	}
	// A key that is just the number is one key per digit; a longer key with
	// the number in it has no meaning for 10 and up.
	num := strconv.Itoa(n)
	var keys []string
	for _, k := range h.dialogs.OptionKeys {
		switch {
		case k == config.OptionN:
			for _, d := range num {
				keys = append(keys, string(d))
			}
		case strings.Contains(k, config.OptionN) && len(num) > 1:
			return nil, fmt.Errorf("option %d has more than one digit, which key %q cannot take", n, k)
		default:
			keys = append(keys, strings.ReplaceAll(k, config.OptionN, num))
		}
	}
	return keys, nil
}
