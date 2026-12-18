// Package config is the schema, the load order and the validation. The
// built-in values live in defaults.go and nowhere else.
package config

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/paths"
)

// Version is the config schema this binary reads. A file with a higher
// version is refused.
const Version = 1

// Duration is a time.Duration written as "5s" in TOML and the environment.
type Duration time.Duration

func (d Duration) Std() time.Duration { return time.Duration(d) }

func (d *Duration) UnmarshalText(b []byte) error {
	v, err := time.ParseDuration(string(b))
	if err != nil {
		return err
	}
	*d = Duration(v)
	return nil
}

func (d Duration) MarshalText() ([]byte, error) {
	s := time.Duration(d).String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return []byte(s), nil
}

type Config struct {
	Version  int      `toml:"version"`
	Paths    Paths    `toml:"paths"`
	Host     Machine  `toml:"host"`
	Rex      Rex      `toml:"rex"`
	Remote   Remote   `toml:"remote"`
	SSHAgent SSHAgent `toml:"ssh_agent"`
	Layout   Layout   `toml:"layout"`
	Timing   Timing   `toml:"timing"`
	Limits   Limits   `toml:"limits"`
	States   States   `toml:"states"`
	Watcher  Watcher  `toml:"watcher"`
	Service  Service  `toml:"service"`
	// Hosts are the other machines, by the name each gives itself in host.name.
	Hosts  map[string]Host  `toml:"hosts,omitempty" env:"-"`
	Agents map[string]Agent `toml:"agents"`
	// IgnoredAgents are the [agents.<name>] sections of File that name no
	// built-in agent, sorted. They were dropped at load.
	IgnoredAgents []string `toml:"-" env:"-"`
	// File is the absolute path of the file Load read; "" when it read none.
	File string `toml:"-" env:"-"`
}

// Machine is this machine as the others name it. An empty Name allows no
// cross-machine command.
type Machine struct {
	Name string `toml:"name"`
}

// Host is another machine. Name is its key in [hosts]; Program, when unset in
// the file, is remote.program (Entries fills both).
type Host struct {
	Name    string   `toml:"-"`
	Server  string   `toml:"server"`
	Program []string `toml:"program,omitempty"`
}

// SSHAgent is when start-agent --host lends this machine's SSH agent.
type SSHAgent struct {
	// Hosts are the machines a start on lends it, unless the start says
	// --forward-ssh-agent=false.
	Hosts []string `toml:"hosts"`
}

// Remote is how a command for another machine is run there.
type Remote struct {
	Program []string `toml:"program"`
	// Session labels the session on the other machine that holds the
	// throwaway blocks.
	Session string   `toml:"session"`
	Timeout Duration `toml:"timeout"`
	// WaitSlice is the longest one call of a wait-for on another machine
	// waits before it is sent again.
	WaitSlice Duration `toml:"wait_slice"`
	// ListTimeout is the longest a listing waits for one other machine.
	ListTimeout Duration `toml:"list_timeout"`
}

// Entries are the machines this one can reach by a name: each [hosts] entry,
// then each label of rex's host list that could name a machine and no key
// already is, case ignored. A [hosts] entry is reached as its server and a
// label as itself, both with remote.program unless the entry sets its own.
// Which of them are one machine is not decided here.
func (c Config) Entries(labels []string) []Host {
	out := make([]Host, 0, len(c.Hosts)+len(labels))
	for _, key := range c.HostNames() {
		out = append(out, c.withProgram(c.Hosts[key], key))
	}
	for _, l := range labels {
		taken := slices.ContainsFunc(out, func(h Host) bool { return strings.EqualFold(h.Name, l) })
		if !taken && c.machineLabel(l) {
			out = append(out, c.withProgram(Host{Server: l}, l))
		}
	}
	return out
}

func (c Config) withProgram(h Host, name string) Host {
	h.Name = name
	if len(h.Program) == 0 {
		h.Program = c.Remote.Program
	}
	h.Program = append([]string(nil), h.Program...)
	return h
}

// machineLabel reports whether a rex label can name another machine: not
// local panes' host, and a valid name. A label equal to this machine's own
// host.name is one, since the machine it points at may be another.
func (c Config) machineLabel(l string) bool {
	return !backend.IsLocalHost(l) && core.ValidName(l, c.Limits.WakeNameLen)
}

// HostNames are the [hosts] keys, sorted.
func (c Config) HostNames() []string { return slices.Sorted(maps.Keys(c.Hosts)) }

type Paths struct {
	// StateDir replaces the XDG state directory; a leading ~ is the home
	// directory.
	StateDir string `toml:"state_dir"`
}

type Rex struct {
	Binary       string   `toml:"binary"`
	CallTimeout  Duration `toml:"call_timeout"`
	ReconnectMin Duration `toml:"reconnect_min"`
	ReconnectMax Duration `toml:"reconnect_max"`
	// EventBuffer is how many events wait for the watcher; EventLineBytes is
	// the longest event line read from `rex events`.
	EventBuffer    int `toml:"event_buffer"`
	EventLineBytes int `toml:"event_line_bytes"`
}

type Layout struct {
	AgentsTab string `toml:"agents_tab"`
	Split     string `toml:"split"`
}

type Timing struct {
	Rest         Duration `toml:"rest"`
	MailGrace    Duration `toml:"mail_grace"`
	WakeGap      Duration `toml:"wake_gap"`
	StallWindow  Duration `toml:"stall_window"`
	SubmitDelay  Duration `toml:"submit_delay"`
	StartTimeout Duration `toml:"start_timeout"`
	// ShowTimeout is the longest focus-pane --show takes to focus the pane and
	// have the Rex app switch to it.
	ShowTimeout Duration `toml:"show_timeout"`
	// InterruptTimeout is how long interrupt waits for an agent to rest after
	// its interrupt key.
	InterruptTimeout Duration `toml:"interrupt_timeout"`
	StoreRescan      Duration `toml:"store_rescan"`
	LockRetry        Duration `toml:"lock_retry"`
	Poll             Duration `toml:"poll"`
	HookTimeout      Duration `toml:"hook_timeout"`
	Prune            Duration `toml:"prune"`
	// ShutdownGrace is how long a stopping watcher lets an in-flight submit
	// finish; ErrorRetry is the pause before a pane is tried again after a
	// store or backend error.
	ShutdownGrace Duration `toml:"shutdown_grace"`
	ErrorRetry    Duration `toml:"error_retry"`
	// OutboxRetry is the first delay between rounds for held mail to a
	// machine; it doubles while the machine is unreachable, up to
	// OutboxRetryMax.
	OutboxRetry    Duration `toml:"outbox_retry"`
	OutboxRetryMax Duration `toml:"outbox_retry_max"`
}

type Limits struct {
	QueueEntries     int      `toml:"queue_entries"`
	QueueEntryBytes  int      `toml:"queue_entry_bytes"`
	MailBodyBytes    int      `toml:"mail_body_bytes"`
	MailSubjectBytes int      `toml:"mail_subject_bytes"`
	HookPayloadBytes int      `toml:"hook_payload_bytes"`
	MailKeepClosed   Duration `toml:"mail_keep_closed"`
	WakeMaxSenders   int      `toml:"wake_max_senders"`
	WakeNameLen      int      `toml:"wake_name_len"`
	PromptLines      int      `toml:"prompt_lines"`
	RemoteReplyBytes int      `toml:"remote_reply_bytes"`
	OutboxKeep       Duration `toml:"outbox_keep"`
	OutboxMessages   int      `toml:"outbox_messages"`
}

type States struct {
	Rest    []string `toml:"rest"`
	Working []string `toml:"working"`
	TurnEnd []string `toml:"turn_end"`
	// TurnEndAs is the state a pane counts as when its turn hook says the turn
	// ended while its record still says working. It must be in rest.
	TurnEndAs string   `toml:"turn_end_as"`
	NeverType []string `toml:"never_type"`
	// ScreenBlocked is the state a screen rule reports for a trust or login
	// screen that the pane's record cannot show. It must be a never-type state.
	ScreenBlocked string `toml:"screen_blocked"`
	// Aliases are the names tuios scripts pass to wait-for, each standing for
	// the listed states.
	Aliases Aliases `toml:"aliases"`
}

type Aliases struct {
	NeedsInput []string `toml:"needs_input"`
	Errored    []string `toml:"errored"`
}

type Watcher struct {
	TypeIntoGeneric bool   `toml:"type_into_generic"`
	ReadCommand     string `toml:"read_command"`
}

// Service is how `service install` names and builds the watcher's unit.
type Service struct {
	// Label names the launchd job; the systemd unit is Label's last
	// dot-separated element plus ".service".
	Label string `toml:"label"`
	// UnitDir is where the unit file is written; a leading ~ is the home
	// directory. The default depends on the OS.
	UnitDir string `toml:"unit_dir"`
	// LockTimeout bounds how long a command that starts the watcher on demand
	// waits for the service lock and the service manager.
	LockTimeout Duration `toml:"lock_timeout"`
	// StopMargin is added to timing.shutdown_grace for the unit's stop
	// timeout, so the service manager never kills a watcher inside its grace.
	StopMargin Duration `toml:"stop_margin"`
	// RestartDelay is the pause before the manager restarts an exited
	// watcher. StartLimitInterval is the window in which systemd counts quick
	// restarts before giving up; zero never gives up.
	RestartDelay       Duration `toml:"restart_delay"`
	StartLimitInterval Duration `toml:"start_limit_interval"`
	// UnloadTimeout bounds the wait for launchd to drop a job before the
	// changed one is loaded.
	UnloadTimeout Duration `toml:"unload_timeout"`
	// After and Wants name the units the watcher's unit is ordered after and
	// pulls in: the Rex server on Linux.
	After []string `toml:"after"`
	Wants []string `toml:"wants"`
	// LogMaxBytes is the size past which install and restart move the macOS
	// log aside (to <log>.1) before the watcher starts again.
	LogMaxBytes int `toml:"log_max_bytes"`
}

type Agent struct {
	App     string   `toml:"app"`
	Command []string `toml:"command"`
	// Flags come only from the user's config file; no built-in agent has any.
	Flags   []string    `toml:"flags" env:"-"`
	Screen  AgentScreen `toml:"screen,omitempty"`
	Dialogs Dialogs     `toml:"dialogs,omitempty"`
	Hooks   Hooks       `toml:"hooks,omitempty"`
	// SubmitDelay replaces timing.submit_delay for this agent when set; an
	// explicit 0s means no delay.
	SubmitDelay *Duration `toml:"submit_delay,omitempty"`
	// InterruptKey is the Rex key that stops the agent's turn. Unset, the agent
	// cannot be interrupted.
	InterruptKey string `toml:"interrupt_key,omitempty"`
	// ClearInputKeys are the Rex keys, sent in one call, that empty the
	// agent's input box at rest. Unset, interrupt leaves the box as it is.
	ClearInputKeys []string `toml:"clear_input_keys,omitempty"`
}

// Hooks names the harness events `rex-agents hook` is called on. Any other
// event it is called on starts a turn.
type Hooks struct {
	// TurnEnd lists the events that end a turn. It is set only for a harness
	// that keeps reporting working to Rex after its turn ends while background
	// work runs.
	TurnEnd []string `toml:"turn_end,omitempty"`
}

// TrustAccept is the one value of dialogs.trust that acts; anything else
// leaves a trust dialog for a person.
const TrustAccept = "accept"

// OptionN stands for an option's number in dialogs.option_keys.
const OptionN = "{n}"

// Dialogs says how an agent's dialogs are answered. Trust is policy and has
// no built-in value; the keys are facts about the harness's screens.
type Dialogs struct {
	// Trust is "accept" to have the folder trust dialog answered with
	// TrustKeys, or empty to leave it alone.
	Trust string `toml:"trust,omitempty"`
	// TrustKeys are the Rex keys that choose "trust this folder".
	TrustKeys []string `toml:"trust_keys,omitempty"`
	// TrustRecordMsg and TrustRecordID are regular expressions the pane's
	// status record (its msg, its child id) must match for the screen to count
	// as the trust dialog. Each one set must match; with neither set the pane
	// must have no record at all.
	TrustRecordMsg string `toml:"trust_record_msg,omitempty"`
	TrustRecordID  string `toml:"trust_record_id,omitempty"`
	// OptionKeys are the Rex keys that choose a numbered option; OptionN in a
	// key is replaced with the option's number.
	OptionKeys []string `toml:"option_keys,omitempty"`
}

type AgentScreen struct {
	NotLoggedIn string `toml:"not_logged_in,omitempty"`
	PromptLine  string `toml:"prompt_line,omitempty"`
	TrustPrompt string `toml:"trust_prompt,omitempty"`
	// OptionLine matches one numbered option of a dialog: group 1 is the
	// number, group 2 the label.
	OptionLine string `toml:"option_line,omitempty"`
	// OptionContinue matches a line that continues the label of the option
	// above it; unset means labels are one line.
	OptionContinue string `toml:"option_continue,omitempty"`
	// PromptCountdown matches text above a dialog's options that changes while
	// the dialog stays the same. The time of the pane's status record takes its
	// place in the prompt's id, so set it only for an agent that keeps that time
	// while a prompt waits. A space in the text may be a line break on a narrow
	// pane.
	PromptCountdown string `toml:"prompt_countdown,omitempty"`
	// FaintInput: the harness draws its input suggestion or placeholder with
	// SGR faint, so faint cells on the prompt line are not typed text.
	FaintInput bool `toml:"faint_input,omitempty"`
	// PlaceholderColors are the foreground colours ("r,g,b", or a palette
	// number) the harness draws things on its prompt line that are not typed
	// text in: placeholder, hints, icons, ghost completions. Cells in any of
	// them are not typed; every other cell is, so a colour not listed (another
	// theme) reads as typed text and holds delivery back.
	PlaceholderColors []string `toml:"placeholder_colors,omitempty"`
	// InputContinue matches a line directly below the prompt line that
	// continues a multi-line draft, whose first line may be empty.
	InputContinue string `toml:"input_continue,omitempty"`
}

// Validate names the offending key in every error.
func (c Config) Validate() error {
	if c.Version < 1 {
		return fmt.Errorf("config version must be positive, got %d", c.Version)
	}
	if c.Version > Version {
		return fmt.Errorf("config version %d is newer than this binary reads (%d)", c.Version, Version)
	}
	durations := map[string]Duration{
		"rex.call_timeout": c.Rex.CallTimeout, "rex.reconnect_min": c.Rex.ReconnectMin, "rex.reconnect_max": c.Rex.ReconnectMax,
		"timing.rest": c.Timing.Rest, "timing.mail_grace": c.Timing.MailGrace, "timing.wake_gap": c.Timing.WakeGap,
		"timing.stall_window": c.Timing.StallWindow, "timing.submit_delay": c.Timing.SubmitDelay,
		"timing.start_timeout": c.Timing.StartTimeout, "timing.show_timeout": c.Timing.ShowTimeout, "timing.interrupt_timeout": c.Timing.InterruptTimeout, "timing.store_rescan": c.Timing.StoreRescan, "timing.lock_retry": c.Timing.LockRetry, "timing.poll": c.Timing.Poll,
		"timing.hook_timeout": c.Timing.HookTimeout, "timing.prune": c.Timing.Prune, "timing.shutdown_grace": c.Timing.ShutdownGrace, "timing.error_retry": c.Timing.ErrorRetry, "service.stop_margin": c.Service.StopMargin, "service.restart_delay": c.Service.RestartDelay, "service.unload_timeout": c.Service.UnloadTimeout, "service.lock_timeout": c.Service.LockTimeout, "limits.mail_keep_closed": c.Limits.MailKeepClosed,
		"remote.timeout": c.Remote.Timeout, "remote.wait_slice": c.Remote.WaitSlice, "remote.list_timeout": c.Remote.ListTimeout, "timing.outbox_retry": c.Timing.OutboxRetry, "timing.outbox_retry_max": c.Timing.OutboxRetryMax,
		"limits.outbox_keep": c.Limits.OutboxKeep,
	}
	ints := map[string]int{
		"limits.queue_entries": c.Limits.QueueEntries, "limits.queue_entry_bytes": c.Limits.QueueEntryBytes,
		"limits.mail_body_bytes": c.Limits.MailBodyBytes, "limits.mail_subject_bytes": c.Limits.MailSubjectBytes, "limits.hook_payload_bytes": c.Limits.HookPayloadBytes, "limits.wake_max_senders": c.Limits.WakeMaxSenders,
		"limits.wake_name_len": c.Limits.WakeNameLen, "limits.prompt_lines": c.Limits.PromptLines,
		"service.log_max_bytes": c.Service.LogMaxBytes, "rex.event_buffer": c.Rex.EventBuffer, "rex.event_line_bytes": c.Rex.EventLineBytes,
		"limits.remote_reply_bytes": c.Limits.RemoteReplyBytes, "limits.outbox_messages": c.Limits.OutboxMessages,
	}
	for _, k := range slices.Sorted(maps.Keys(durations)) {
		if durations[k] <= 0 {
			return fmt.Errorf("%s must be positive, got %s", k, time.Duration(durations[k]))
		}
	}
	if c.Remote.WaitSlice > 0 && c.Remote.WaitSlice < Duration(time.Millisecond) {
		return fmt.Errorf("remote.wait_slice must be at least 1ms, got %s", time.Duration(c.Remote.WaitSlice))
	}
	for _, k := range slices.Sorted(maps.Keys(ints)) {
		if ints[k] <= 0 {
			return fmt.Errorf("%s must be positive, got %d", k, ints[k])
		}
	}
	if c.Service.StartLimitInterval < 0 {
		return fmt.Errorf("service.start_limit_interval must not be negative, got %s", time.Duration(c.Service.StartLimitInterval))
	}
	if c.Rex.ReconnectMin > c.Rex.ReconnectMax {
		return fmt.Errorf("rex.reconnect_min (%s) is above rex.reconnect_max (%s)", time.Duration(c.Rex.ReconnectMin), time.Duration(c.Rex.ReconnectMax))
	}
	if c.Timing.OutboxRetry > c.Timing.OutboxRetryMax {
		return fmt.Errorf("timing.outbox_retry (%s) is above timing.outbox_retry_max (%s)", time.Duration(c.Timing.OutboxRetry), time.Duration(c.Timing.OutboxRetryMax))
	}
	required := map[string]string{
		"rex.binary": c.Rex.Binary, "service.label": c.Service.Label, "service.unit_dir": c.Service.UnitDir, "layout.agents_tab": c.Layout.AgentsTab, "watcher.read_command": c.Watcher.ReadCommand,
		"remote.session": c.Remote.Session,
	}
	for _, k := range slices.Sorted(maps.Keys(required)) {
		if required[k] == "" {
			return fmt.Errorf("%s must not be empty", k)
		}
	}
	// Any absolute home stands in here: only whether the result is absolute counts.
	if p := c.Paths.StateDir; p != "" && !filepath.IsAbs(paths.ExpandHome(p, "/")) {
		return fmt.Errorf("paths.state_dir %q must be an absolute path or start with ~/", p)
	}
	if err := c.validateHosts(); err != nil {
		return err
	}
	if len(c.States.Rest) == 0 || len(c.States.Working) == 0 || len(c.States.NeverType) == 0 {
		return fmt.Errorf("states.rest, states.working and states.never_type must not be empty")
	}
	for _, s := range c.States.Rest {
		for _, n := range c.States.NeverType {
			if s == n {
				return fmt.Errorf("state %q is in both states.rest and states.never_type", s)
			}
		}
	}
	if err := c.validateStates(); err != nil {
		return err
	}
	for name, a := range c.Agents {
		if a.App == "" || len(a.Command) == 0 {
			return fmt.Errorf("agents.%s needs app and command", name)
		}
		if a.SubmitDelay != nil && *a.SubmitDelay < 0 {
			return fmt.Errorf("agents.%s.submit_delay must not be negative, got %s", name, time.Duration(*a.SubmitDelay))
		}
		if err := a.validateDialogs(name); err != nil {
			return err
		}
		if err := a.validateInputColours(name); err != nil {
			return err
		}
	}
	return c.validateLayoutAndScreens()
}

// validateHosts refuses the host name local panes carry, and any machine name
// that cleaning would alter, so a name is shown and matched exactly as configured.
func (c Config) validateHosts() error {
	if len(c.Remote.Program) == 0 || c.Remote.Program[0] == "" {
		return fmt.Errorf("remote.program must not be empty")
	}
	check := func(key, name string) error {
		if backend.IsLocalHost(name) {
			return fmt.Errorf("%s %q is reserved: it names this machine's own panes", key, name)
		}
		if !core.ValidName(name, c.Limits.WakeNameLen) {
			return fmt.Errorf("%s %q must be 1 to %d characters of A-Z, a-z, 0-9, '.', '_' and '-' (limits.wake_name_len)", key, name, c.Limits.WakeNameLen)
		}
		return nil
	}
	if c.Host.Name != "" {
		if err := check("host.name", c.Host.Name); err != nil {
			return err
		}
	}
	seen := map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(c.Hosts)) {
		if err := check("hosts."+name, name); err != nil {
			return err
		}
		if other, dup := seen[strings.ToLower(name)]; dup {
			return fmt.Errorf("hosts.%s and hosts.%s differ only by case; host names ignore case", other, name)
		}
		seen[strings.ToLower(name)] = name
		if strings.EqualFold(name, c.Host.Name) {
			return fmt.Errorf("hosts.%s is this machine's own host.name; [hosts] lists the other machines", name)
		}
		if c.Hosts[name].Server == "" {
			return fmt.Errorf("hosts.%s.server must not be empty", name)
		}
		if p := c.Hosts[name].Program; len(p) > 0 && p[0] == "" {
			return fmt.Errorf("hosts.%s.program must not start with an empty word", name)
		}
	}
	return nil
}
