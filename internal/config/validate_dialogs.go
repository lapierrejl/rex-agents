package config

import (
	"fmt"
	"regexp"
)

// validateDialogs refuses a trust policy that has nothing to act on, so
// "accept" never presses keys on a guess.
func (a Agent) validateDialogs(name string) error {
	d := a.Dialogs
	switch d.Trust {
	case "", TrustAccept:
	default:
		return fmt.Errorf("agents.%s.dialogs.trust must be %q or empty, got %q", name, TrustAccept, d.Trust)
	}
	if d.Trust == TrustAccept {
		if a.Screen.TrustPrompt == "" {
			return fmt.Errorf("agents.%s.dialogs.trust = %q needs agents.%s.screen.trust_prompt", name, TrustAccept, name)
		}
		if len(d.TrustKeys) == 0 {
			return fmt.Errorf("agents.%s.dialogs.trust = %q needs agents.%s.dialogs.trust_keys", name, TrustAccept, name)
		}
	}
	if _, _, err := a.TrustRecord(name); err != nil {
		return err
	}
	if a.Screen.OptionLine != "" && len(d.OptionKeys) == 0 {
		return fmt.Errorf("agents.%s.screen.option_line needs agents.%s.dialogs.option_keys", name, name)
	}
	return nil
}

var colourRule = regexp.MustCompile(`^(\d{1,3},\d{1,3},\d{1,3}|\d{1,3})$`)

// validateInputColours checks the colours that tell a prompt line's
// placeholder, hints and icons from typed text.
func (a Agent) validateInputColours(name string) error {
	for _, c := range a.Screen.PlaceholderColors {
		if !colourRule.MatchString(c) {
			return fmt.Errorf("agents.%s.screen.placeholder_colors entries must be \"r,g,b\" or a palette number, got %q", name, c)
		}
	}
	return nil
}
