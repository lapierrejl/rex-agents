package config

import (
	"runtime"
	"time"
)

// Defaults are the built-in values, documented by `config show --defaults`.
// No agent has built-in flags: only the user's config.toml may set them.
func Defaults() Config { return DefaultsFor(runtime.GOOS) }

// unitDirs is where each OS's service manager reads the watcher's unit. A
// leading ~ is the home directory. launchd loads every plist in
// ~/Library/LaunchAgents at login, so the macOS default sits beside the app's
// own files instead; systemd's own user directory needs no `link`.
var unitDirs = map[string]string{
	"darwin": "~/Library/Application Support/rex-agents",
	"linux":  "~/.config/systemd/user",
}

// DefaultsFor is Defaults for one OS, so a test can read another OS's values.
func DefaultsFor(goos string) Config {
	return Config{
		Version: Version,
		Rex: Rex{
			Binary:         "rex",
			CallTimeout:    Duration(10 * time.Second),
			ReconnectMin:   Duration(time.Second),
			ReconnectMax:   Duration(30 * time.Second),
			EventBuffer:    64,
			EventLineBytes: 8 * 1024 * 1024,
		},
		Remote: Remote{
			Program:     []string{"rex-agents"},
			Session:     "rex-agents",
			Timeout:     Duration(20 * time.Second),
			WaitSlice:   Duration(time.Minute),
			ListTimeout: Duration(2 * time.Second),
		},
		SSHAgent: SSHAgent{Hosts: []string{}},
		Layout:   Layout{AgentsTab: "agents", Split: "right"},
		Timing: Timing{
			Rest:             Duration(time.Second),
			MailGrace:        Duration(5 * time.Second),
			WakeGap:          Duration(30 * time.Second),
			StallWindow:      Duration(5 * time.Second),
			SubmitDelay:      Duration(500 * time.Millisecond),
			StartTimeout:     Duration(120 * time.Second),
			ShowTimeout:      Duration(10 * time.Second),
			InterruptTimeout: Duration(10 * time.Second),
			StoreRescan:      Duration(5 * time.Second),
			LockRetry:        Duration(10 * time.Millisecond),
			Poll:             Duration(250 * time.Millisecond),
			HookTimeout:      Duration(2 * time.Second),
			Prune:            Duration(time.Hour),
			ShutdownGrace:    Duration(5 * time.Second),
			ErrorRetry:       Duration(time.Second),
			OutboxRetry:      Duration(30 * time.Second),
			OutboxRetryMax:   Duration(5 * time.Minute),
		},
		Service: Service{
			Label:              "com.lapierrejl.rex-agents",
			UnitDir:            unitDirs[goos],
			LockTimeout:        Duration(10 * time.Second),
			StopMargin:         Duration(5 * time.Second),
			RestartDelay:       Duration(5 * time.Second),
			StartLimitInterval: 0,
			UnloadTimeout:      Duration(10 * time.Second),
			After:              []string{"rex.service", "rex.socket"},
			Wants:              []string{"rex.service"},
			LogMaxBytes:        1024 * 1024,
		},
		Limits: Limits{
			QueueEntries:     8,
			QueueEntryBytes:  16 * 1024,
			MailBodyBytes:    4096,
			MailSubjectBytes: 200,
			HookPayloadBytes: 8 * 1024 * 1024,
			MailKeepClosed:   Duration(168 * time.Hour),
			WakeMaxSenders:   3,
			WakeNameLen:      24,
			PromptLines:      40,
			RemoteReplyBytes: 1024 * 1024,
			OutboxKeep:       Duration(72 * time.Hour),
			OutboxMessages:   100,
		},
		States: States{
			Rest:          []string{"idle", "done"},
			Working:       []string{"working"},
			TurnEnd:       []string{"done"},
			TurnEndAs:     "done",
			NeverType:     []string{"blocked", "error"},
			ScreenBlocked: "blocked",
			Aliases:       Aliases{NeedsInput: []string{"blocked"}, Errored: []string{"error"}},
		},
		Watcher: Watcher{
			TypeIntoGeneric: true,
			ReadCommand:     "rex-agents read-agent-messages --unread",
		},
		Agents: map[string]Agent{
			"claude": {
				App: "claude-code", Command: []string{"claude"},
				Screen: AgentScreen{
					NotLoggedIn: "Not logged in", PromptLine: "^❯ ", FaintInput: true, InputContinue: `^ {2,}\S`, TrustPrompt: "I trust this folder",
					OptionLine: `^\s*(?:❯\s*)?(\d+)\.\s+(\S.*?)\s*$`, OptionContinue: `^ {2,}\S`,
					PromptCountdown: `automatically\s+block\s+this\s+request\s+in\s+\d+:\d+`,
				},
				// The trust dialog's options are unnumbered and its cursor starts on "No, exit".
				Dialogs: Dialogs{
					TrustKeys: []string{"down", "enter"}, TrustRecordMsg: `^trust this folder$`, OptionKeys: []string{OptionN},
				},
				Hooks:          Hooks{TurnEnd: []string{"Stop"}},
				InterruptKey:   "escape",
				ClearInputKeys: []string{"escape", "escape"},
			},
			// omp draws its prompt, hint icons, hint and ghost completion in these colours.
			// One ctrl+c empties its input box; a second in quick succession quits it.
			"omp": {App: "omp", Command: []string{"omp"}, Screen: AgentScreen{
				PromptLine: "^╰─ ", PlaceholderColors: []string{"0,180,255", "107,114,128"}, InputContinue: `^ {2,}\S`,
			}, Hooks: Hooks{TurnEnd: []string{"agent_end"}}, InterruptKey: "escape", ClearInputKeys: []string{"ctrl+c"}},
			// Codex has no clear-input keys: ctrl+c, the one key that empties its
			// box, quits Codex when the box is already empty.
			"codex": {App: "codex", Command: []string{"codex"}, Screen: AgentScreen{
				PromptLine: "^› ", FaintInput: true, InputContinue: `^ {2,}\S`,
				TrustPrompt: `Trust this folder\?`,
				OptionLine:  `^\s*(?:›\s*)?(\d+)\.\s+(\S.*?)\s*$`, OptionContinue: `^ {2,}\S`,
			}, Dialogs: Dialogs{
				TrustKeys: []string{"1", "enter"}, TrustRecordID: `^startup/trust$`, OptionKeys: []string{OptionN, "enter"},
			}, Hooks: Hooks{TurnEnd: []string{"Stop"}}, SubmitDelay: ptr(Duration(2 * time.Second)), InterruptKey: "escape"},
		},
	}
}

func ptr[T any](v T) *T { return &v }
