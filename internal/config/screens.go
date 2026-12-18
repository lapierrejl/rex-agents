package config

import (
	"fmt"
	"regexp"
)

// Screens are an agent's screen rules, compiled. This is the one place the
// regular expressions are parsed, for validation and for the adapters.
type Screens struct {
	NotLoggedIn, PromptLine, TrustPrompt, OptionLine, OptionContinue, PromptCountdown, InputContinue *regexp.Regexp
}

// Screens compiles the rules of agent name; an unset rule is nil. Errors name
// the config key.
func (a Agent) Screens(name string) (Screens, error) {
	var s Screens
	for _, r := range []struct {
		dst  **regexp.Regexp
		key  string
		expr string
	}{
		{&s.NotLoggedIn, "not_logged_in", a.Screen.NotLoggedIn},
		{&s.PromptLine, "prompt_line", a.Screen.PromptLine},
		{&s.TrustPrompt, "trust_prompt", a.Screen.TrustPrompt},
		{&s.OptionLine, "option_line", a.Screen.OptionLine},
		{&s.OptionContinue, "option_continue", a.Screen.OptionContinue},
		{&s.PromptCountdown, "prompt_countdown", a.Screen.PromptCountdown},
		{&s.InputContinue, "input_continue", a.Screen.InputContinue},
	} {
		if r.expr == "" {
			continue
		}
		re, err := regexp.Compile(r.expr)
		if err != nil {
			return Screens{}, fmt.Errorf("agents.%s.screen.%s is not a valid regular expression: %w", name, r.key, err)
		}
		*r.dst = re
	}
	return s, nil
}

// TrustRecord compiles the record rules of agent name's trust dialog; an
// unset rule is nil.
func (a Agent) TrustRecord(name string) (msg, id *regexp.Regexp, err error) {
	for _, r := range []struct {
		dst  **regexp.Regexp
		key  string
		expr string
	}{
		{&msg, "trust_record_msg", a.Dialogs.TrustRecordMsg},
		{&id, "trust_record_id", a.Dialogs.TrustRecordID},
	} {
		if r.expr == "" {
			continue
		}
		re, cerr := regexp.Compile(r.expr)
		if cerr != nil {
			return nil, nil, fmt.Errorf("agents.%s.dialogs.%s is not a valid regular expression: %w", name, r.key, cerr)
		}
		*r.dst = re
	}
	return msg, id, nil
}
