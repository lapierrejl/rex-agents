package config

import (
	"io/fs"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
)

func testEnv(vars map[string]string, files map[string]string) Env {
	return Env{
		Lookup: func(k string) (string, bool) { v, ok := vars[k]; return v, ok },
		ReadFile: func(p string) ([]byte, error) {
			if s, ok := files[p]; ok {
				return []byte(s), nil
			}
			return nil, fs.ErrNotExist
		},
	}
}

const xdgFile = "/h/.config/rex-agents/config.toml"

func TestNoAgentHasBuiltInFlags(t *testing.T) {
	for name, a := range Defaults().Agents {
		if len(a.Flags) != 0 {
			t.Errorf("agents.%s has built-in flags %v", name, a.Flags)
		}
	}
	cfg, err := Load(testEnv(map[string]string{"HOME": "/h"}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg, Defaults()) {
		t.Fatal("with no file and no variables, Load should return the defaults")
	}
}

func TestLoad(t *testing.T) {
	home := map[string]string{"HOME": "/h"}
	cases := []struct {
		name    string
		vars    map[string]string
		files   map[string]string
		check   func(t *testing.T, c Config)
		wantErr string
	}{
		{
			name:  "file overrides a default and keeps the rest",
			files: map[string]string{xdgFile: "[timing]\nrest = \"2s\"\n"},
			check: func(t *testing.T, c Config) {
				if c.Timing.Rest.Std() != 2*time.Second || c.Timing.MailGrace.Std() != 5*time.Second {
					t.Fatalf("timing = %+v", c.Timing)
				}
			},
		},
		{
			name:  "a file's agent flags keep the built-in app and command",
			files: map[string]string{xdgFile: "[agents.claude]\nflags = [\"--model\", \"sonnet\"]\n"},
			check: func(t *testing.T, c Config) {
				a := c.Agents["claude"]
				if !reflect.DeepEqual(a.Flags, []string{"--model", "sonnet"}) || a.App != "claude-code" || a.Screen.NotLoggedIn == "" {
					t.Fatalf("claude = %+v", a)
				}
			},
		},
		{
			name:  "a section for an agent that is not built in is ignored whole and named",
			files: map[string]string{xdgFile: "[agents.devin]\napp = 1\ngone = 1\n[agents.claude]\nflags = [\"--x\"]\n"},
			check: func(t *testing.T, c Config) {
				if _, ok := c.Agents["devin"]; ok || len(c.Agents) != 3 || !reflect.DeepEqual(c.Agents["claude"].Flags, []string{"--x"}) {
					t.Fatalf("agents = %+v", c.Agents)
				}
				if !reflect.DeepEqual(c.IgnoredAgents, []string{"devin"}) {
					t.Fatalf("ignored = %q", c.IgnoredAgents)
				}
			},
		},
		{
			name:  "environment beats the file",
			vars:  map[string]string{"REX_AGENTS_TIMING_REST": "3s", "REX_AGENTS_LIMITS_QUEUE_ENTRIES": "2", "REX_AGENTS_WATCHER_TYPE_INTO_GENERIC": "false"},
			files: map[string]string{xdgFile: "[timing]\nrest = \"2s\"\n"},
			check: func(t *testing.T, c Config) {
				if c.Timing.Rest.Std() != 3*time.Second || c.Limits.QueueEntries != 2 || c.Watcher.TypeIntoGeneric {
					t.Fatalf("got %+v %+v %+v", c.Timing, c.Limits, c.Watcher)
				}
			},
		},
		{
			name: "environment sets another agent key and a comma list",
			vars: map[string]string{"REX_AGENTS_AGENTS_CLAUDE_APP": "claude-dev", "REX_AGENTS_STATES_REST": "idle,done,paused"},
			check: func(t *testing.T, c Config) {
				if c.Agents["claude"].App != "claude-dev" || !reflect.DeepEqual(c.States.Rest, []string{"idle", "done", "paused"}) {
					t.Fatalf("got %+v %+v", c.Agents["claude"], c.States)
				}
			},
		},
		{
			name: "a list value that starts with [ is a TOML array, so an item may hold a comma",
			vars: map[string]string{"REX_AGENTS_AGENTS_CLAUDE_COMMAND": `["claude", "--note=a,b"]`},
			check: func(t *testing.T, c Config) {
				if !reflect.DeepEqual(c.Agents["claude"].Command, []string{"claude", "--note=a,b"}) {
					t.Fatalf("command = %q", c.Agents["claude"].Command)
				}
			},
		},
		{name: "agent flags are not read from the environment", vars: map[string]string{"REX_AGENTS_AGENTS_CLAUDE_FLAGS": "--model,haiku"}, wantErr: "REX_AGENTS_AGENTS_CLAUDE_FLAGS is not read from the environment"},
		{name: "a malformed array names the variable", vars: map[string]string{"REX_AGENTS_STATES_REST": `["idle"`}, wantErr: "REX_AGENTS_STATES_REST"},
		{
			name:  "REX_AGENTS_CONFIG names another file",
			vars:  map[string]string{"REX_AGENTS_CONFIG": "/etc/x.toml"},
			files: map[string]string{"/etc/x.toml": "[layout]\nagents_tab = \"work\"\n"},
			check: func(t *testing.T, c Config) {
				if c.Layout.AgentsTab != "work" {
					t.Fatalf("layout = %+v", c.Layout)
				}
			},
		},
		{name: "REX_AGENTS_CONFIG must exist", vars: map[string]string{"REX_AGENTS_CONFIG": "/nope.toml"}, wantErr: "/nope.toml"},
		{name: "bad duration names the variable", vars: map[string]string{"REX_AGENTS_TIMING_REST": "soon"}, wantErr: "REX_AGENTS_TIMING_REST"},
		{name: "bad int names the variable", vars: map[string]string{"REX_AGENTS_LIMITS_QUEUE_ENTRIES": "many"}, wantErr: "REX_AGENTS_LIMITS_QUEUE_ENTRIES"},
		{name: "newer version refused", files: map[string]string{xdgFile: "version = 2\n"}, wantErr: "version 2 is newer"},
		{name: "unknown key refused", files: map[string]string{xdgFile: "[timing]\nrset = \"1s\"\n"}, wantErr: "timing.rset"},
		{name: "non-positive duration refused", files: map[string]string{xdgFile: "[timing]\nrest = \"0s\"\n"}, wantErr: "timing.rest"},
		{name: "rest and never_type may not overlap", vars: map[string]string{"REX_AGENTS_STATES_NEVER_TYPE": "blocked,idle"}, wantErr: "idle"},
		{name: "a built-in agent's section still needs app", files: map[string]string{xdgFile: "[agents.claude]\napp = \"\"\n"}, wantErr: "agents.claude needs app and command"},
		{name: "a built-in agent's unknown key refused", files: map[string]string{xdgFile: "[agents.claude]\ngone = 1\n"}, wantErr: "agents.claude.gone"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			vars := map[string]string{}
			for k, v := range home {
				vars[k] = v
			}
			for k, v := range c.vars {
				vars[k] = v
			}
			cfg, err := Load(testEnv(vars, c.files))
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("err = %v, want it to mention %q", err, c.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			c.check(t, cfg)
		})
	}
}

func TestRenderedDefaultsLoadBackToTheDefaults(t *testing.T) {
	for _, goos := range []string{"darwin", "linux"} {
		t.Run(goos, func(t *testing.T) {
			text, err := Render(DefaultsFor(goos))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(text, `mail_keep_closed = "168h"`) {
				t.Fatalf("durations should print short:\n%s", text)
			}
			got, err := Load(testEnv(map[string]string{"HOME": "/h"}, map[string]string{xdgFile: text}))
			if err != nil {
				t.Fatal(err)
			}
			if got.File != xdgFile {
				t.Fatalf("File %q, want %q", got.File, xdgFile)
			}
			if got.File = ""; !reflect.DeepEqual(got, DefaultsFor(goos)) {
				t.Fatalf("round trip changed the config:\n%+v", got)
			}
		})
	}
}

// Only the service's unit directory differs between OSes, and each OS has one.
func TestDefaultsDifferBetweenOSesOnlyInTheUnitDir(t *testing.T) {
	mac, linux := DefaultsFor("darwin"), DefaultsFor("linux")
	if mac.Service.UnitDir == "" || linux.Service.UnitDir == "" || mac.Service.UnitDir == linux.Service.UnitDir {
		t.Fatalf("unit dirs: %q, %q", mac.Service.UnitDir, linux.Service.UnitDir)
	}
	linux.Service.UnitDir = mac.Service.UnitDir
	if !reflect.DeepEqual(mac, linux) {
		t.Fatal("the defaults differ by OS in more than service.unit_dir")
	}
}

// A field added to Agent must reach the loaded config when the file sets it.
func TestEveryAgentFieldCanBeSetFromTheFile(t *testing.T) {
	var tables []string
	var leaves []string
	var walk func(ty reflect.Type, prefix string) (lines []string)
	walk = func(ty reflect.Type, prefix string) (lines []string) {
		for i := 0; i < ty.NumField(); i++ {
			f := ty.Field(i)
			key := strings.Split(f.Tag.Get("toml"), ",")[0]
			switch {
			case f.Type.Kind() == reflect.Struct:
				tables = append(tables, "[agents.claude."+prefix+key+"]")
				tables = append(tables, walk(f.Type, prefix+key+".")...)
			case f.Type.Kind() == reflect.Bool:
				lines = append(lines, key+" = true")
				leaves = append(leaves, prefix+key)
			case f.Type.Kind() == reflect.String:
				lines = append(lines, key+" = "+strconv.Quote(fileValue(key)))
				leaves = append(leaves, prefix+key)
			case f.Type == reflect.TypeOf([]string{}):
				lines = append(lines, key+" = "+strconv.Quote(fileList(prefix + key)[0])[:0]+`["`+fileList(prefix + key)[0]+`"]`)
				leaves = append(leaves, prefix+key)
			case f.Type == reflect.TypeOf((*Duration)(nil)):
				lines = append(lines, key+` = "7s"`)
				leaves = append(leaves, prefix+key)
			default:
				t.Fatalf("agent field %s has type %s: teach this test to set it", key, f.Type)
			}
		}
		return lines
	}
	text := "[agents.claude]\n" + strings.Join(walk(reflect.TypeOf(Agent{}), ""), "\n") + "\n" + strings.Join(tables, "\n")
	cfg, err := Load(testEnv(map[string]string{"HOME": "/h"}, map[string]string{xdgFile: text}))
	if err != nil {
		t.Fatal(err)
	}
	for _, leaf := range leaves {
		v := reflect.ValueOf(cfg.Agents["claude"])
		for _, part := range strings.Split(leaf, ".") {
			v = fieldByToml(v, part)
		}
		switch got := v.Interface().(type) {
		case string:
			if got != fileValue(leaf[strings.LastIndex(leaf, ".")+1:]) {
				t.Errorf("agents.claude.%s was not loaded from the file: %q", leaf, got)
			}
		case bool:
			if !got {
				t.Errorf("agents.claude.%s was not loaded from the file", leaf)
			}
		case *Duration:
			if got == nil || *got != Duration(7*time.Second) {
				t.Errorf("agents.claude.%s was not loaded from the file: %v", leaf, got)
			}
		case []string:
			if want := fileList(leaf); !reflect.DeepEqual(got, want) {
				t.Errorf("agents.claude.%s was not loaded from the file: %q", leaf, got)
			}
		}
	}
}

// fileValue is what the test writes for a string key: the one value a policy
// key accepts, else a marker.
func fileValue(key string) string {
	switch key {
	case "trust":
		return TrustAccept
	}
	return "from-file"
}

// fileList is the list the test writes for a list key: colours must be valid.
func fileList(leaf string) []string {
	if strings.HasSuffix(leaf, "placeholder_colors") {
		return []string{"1,2,3"}
	}
	return []string{"from-file"}
}

func fieldByToml(v reflect.Value, key string) reflect.Value {
	for i := 0; i < v.NumField(); i++ {
		if strings.Split(v.Type().Field(i).Tag.Get("toml"), ",")[0] == key {
			return v.Field(i)
		}
	}
	panic("no field " + key)
}

// The defaults block in the design is what `config show --defaults` prints.
func TestDesignDocumentsTheDefaults(t *testing.T) {
	doc, err := os.ReadFile("../../docs/DESIGN.md")
	if err != nil {
		t.Fatal(err)
	}
	text := string(doc)
	_, after, ok := strings.Cut(text, "### Built-in defaults")
	if !ok {
		t.Fatal("DESIGN.md has no Built-in defaults section")
	}
	_, block, _ := strings.Cut(after, "```toml\n")
	block, _, _ = strings.Cut(block, "```")
	// The block shows the macOS values on every OS.
	want, err := Render(DefaultsFor("darwin"))
	if err != nil {
		t.Fatal(err)
	}
	if block != want {
		t.Fatalf("DESIGN.md section 7 differs from the defaults; paste `go run ./cmd/rex-agents config show --defaults`:\n%s", want)
	}
}

func TestValidateRejectsBadScreenRulesAndSplit(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(*Config)
		key  string
	}{
		"screen regexp": {func(c *Config) {
			a := c.Agents["claude"]
			a.Screen.NotLoggedIn = "(unclosed"
			c.Agents["claude"] = a
		}, "agents.claude.screen.not_logged_in"},
		"prompt regexp": {func(c *Config) {
			a := c.Agents["codex"]
			a.Screen.PromptLine = "[x"
			c.Agents["codex"] = a
		}, "agents.codex.screen.prompt_line"},
		"split":     {func(c *Config) { c.Layout.Split = "diagonal" }, "layout.split"},
		"duplicate": {func(c *Config) { a := c.Agents["omp"]; a.App = "codex"; c.Agents["omp"] = a }, "already used"},
	} {
		t.Run(name, func(t *testing.T) {
			c := Defaults()
			tc.edit(&c)
			err := c.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.key) {
				t.Fatalf("want an error naming %q, got %v", tc.key, err)
			}
		})
	}
	if err := Defaults().Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestValidateRequiresTheNewLimitsAndNeverTypeStates(t *testing.T) {
	for key, edit := range map[string]func(*Config){
		"limits.prompt_lines": func(c *Config) { c.Limits.PromptLines = 0 },
		"rex.event_buffer":    func(c *Config) { c.Rex.EventBuffer = 0 },
		"remote.wait_slice":   func(c *Config) { c.Remote.WaitSlice = 0 },
		// It is sent as whole milliseconds: 0 would mean wait for ever.
		"remote.wait_slice must be at least 1ms": func(c *Config) { c.Remote.WaitSlice = Duration(500 * time.Microsecond) },
		"rex.event_line_bytes":                   func(c *Config) { c.Rex.EventLineBytes = -1 },
		"states.never_type":                      func(c *Config) { c.States.NeverType = nil },
	} {
		c := Defaults()
		edit(&c)
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("%s: %v", key, err)
		}
	}
}

func TestStateDirMustBeAbsoluteOrUnderHome(t *testing.T) {
	for name, tc := range map[string]struct {
		file    string
		vars    map[string]string
		wantErr string
	}{
		"absolute":                   {file: "[paths]\nstate_dir = \"/s\"\n"},
		"under home":                 {file: "[paths]\nstate_dir = \"~/s\"\n"},
		"relative":                   {file: "[paths]\nstate_dir = \"s\"\n", wantErr: `paths.state_dir "s" must be an absolute path or start with ~/`},
		"another user's home":        {file: "[paths]\nstate_dir = \"~bob/s\"\n", wantErr: "paths.state_dir"},
		"relative, from environment": {vars: map[string]string{"REX_AGENTS_PATHS_STATE_DIR": "s"}, wantErr: "paths.state_dir"},
	} {
		t.Run(name, func(t *testing.T) {
			vars := map[string]string{"HOME": "/h"}
			for k, v := range tc.vars {
				vars[k] = v
			}
			_, err := Load(testEnv(vars, map[string]string{xdgFile: tc.file}))
			if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("err = %v, want %q", err, tc.wantErr)
			}
		})
	}
}

func TestValidateRefusesAnOutboxRetryAboveItsMax(t *testing.T) {
	c := Defaults()
	c.Timing.OutboxRetry, c.Timing.OutboxRetryMax = Duration(time.Minute), Duration(30*time.Second)
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "timing.outbox_retry (1m0s) is above timing.outbox_retry_max (30s)") {
		t.Fatal(err)
	}
	c.Timing.OutboxRetryMax = c.Timing.OutboxRetry
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestValidateChecksAliasesAndScreenBlockedAgainstTheStateLists(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(*Config)
		want string
	}{
		"unknown alias state":           {func(c *Config) { c.States.Aliases.Errored = []string{"exploded"} }, "states.aliases.errored"},
		"empty alias":                   {func(c *Config) { c.States.Aliases.NeedsInput = nil }, "states.aliases.needs_input"},
		"screen_blocked not never_type": {func(c *Config) { c.States.ScreenBlocked = "idle" }, "states.screen_blocked"},
		"screen_blocked unset":          {func(c *Config) { c.States.ScreenBlocked = "" }, "states.screen_blocked"},
		"turn_end_as not rest":          {func(c *Config) { c.States.TurnEndAs = "working" }, "states.turn_end_as"},
	} {
		t.Run(name, func(t *testing.T) {
			c := Defaults()
			tc.edit(&c)
			if err := c.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want an error naming %q, got %v", tc.want, err)
			}
		})
	}
	c := Defaults()
	c.States.Aliases.NeedsInput = []string{"blocked", "error", "working", "idle"}
	if err := c.Validate(); err != nil {
		t.Fatalf("aliases may name any known state: %v", err)
	}
}

func TestVersionMustBePositiveWhenSet(t *testing.T) {
	for _, v := range []int{0, -1} {
		c := Defaults()
		c.Version = v
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "version") {
			t.Errorf("version %d: %v", v, err)
		}
	}
	if err := Defaults().Validate(); err != nil {
		t.Fatalf("the default version: %v", err)
	}
	env := Env{
		Lookup: func(k string) (string, bool) {
			if k == "HOME" {
				return "/home/u", true
			}
			return "", false
		},
		ReadFile: func(string) ([]byte, error) { return []byte("version = 0\n"), nil },
	}
	if _, err := Load(env); err == nil || !strings.Contains(err.Error(), "version") {
		t.Fatalf("a file saying version = 0: %v", err)
	}
	env.ReadFile = func(string) ([]byte, error) { return []byte("[timing]\npoll = \"1s\"\n"), nil }
	if c, err := Load(env); err != nil || c.Version != Version {
		t.Fatalf("a file without a version: %v, version %d", err, c.Version)
	}
}

func TestAListFromTheEnvironmentIsExactlyOneArray(t *testing.T) {
	load := func(v string) (Config, error) {
		return Load(Env{
			Lookup: func(k string) (string, bool) {
				switch k {
				case "HOME":
					return "/home/u", true
				case "REX_AGENTS_STATES_ALIASES_NEEDS_INPUT":
					return v, true
				}
				return "", false
			},
			ReadFile: func(string) ([]byte, error) { return nil, os.ErrNotExist },
		})
	}
	if c, err := load(`["blocked", "error"]`); err != nil || strings.Join(c.States.Aliases.NeedsInput, ",") != "blocked,error" {
		t.Fatalf("%v %v", err, c.States.Aliases.NeedsInput)
	}
	for _, bad := range []string{"[\"blocked\"]\nother = 1", "[\"blocked\"]\nv = [\"error\"]", "[\"blocked\"]\n[t]"} {
		if _, err := load(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestAliasesCanBeOverriddenFromTheEnvironment(t *testing.T) {
	env := Env{
		Lookup: func(k string) (string, bool) {
			v, ok := map[string]string{"HOME": "/home/u", "REX_AGENTS_STATES_ALIASES_NEEDS_INPUT": "blocked,error"}[k]
			return v, ok
		},
		ReadFile: func(string) ([]byte, error) { return nil, os.ErrNotExist },
	}
	c, err := Load(env)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(c.States.Aliases.NeedsInput, ","); got != "blocked,error" {
		t.Fatalf("%q", got)
	}
}

func TestValidateDialogs(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(*Agent)
		key  string
	}{
		"unknown policy":             {func(a *Agent) { a.Dialogs.Trust = "yes" }, "agents.claude.dialogs.trust"},
		"accept without a screen":    {func(a *Agent) { a.Dialogs.Trust, a.Screen.TrustPrompt = TrustAccept, "" }, "screen.trust_prompt"},
		"accept without keys":        {func(a *Agent) { a.Dialogs.Trust, a.Dialogs.TrustKeys = TrustAccept, nil }, "trust_keys"},
		"bad record regexp":          {func(a *Agent) { a.Dialogs.TrustRecordMsg = "(x" }, "trust_record_msg"},
		"options without their keys": {func(a *Agent) { a.Dialogs.OptionKeys = nil }, "option_keys"},
	} {
		t.Run(name, func(t *testing.T) {
			c := Defaults()
			a := c.Agents["claude"]
			tc.edit(&a)
			c.Agents["claude"] = a
			if err := c.Validate(); err == nil || !strings.Contains(err.Error(), tc.key) {
				t.Fatalf("err %v, want it to name %s", err, tc.key)
			}
		})
	}
	if err := Defaults().Validate(); err != nil {
		t.Fatal(err)
	}
	for n, a := range Defaults().Agents {
		if a.Dialogs.Trust != "" {
			t.Errorf("agents.%s has a built-in trust policy %q: only the user's config sets it", n, a.Dialogs.Trust)
		}
	}
}

func TestValidateInputColours(t *testing.T) {
	for name, tc := range map[string][]string{"word": {"grey"}, "short": {"1,2"}, "one bad": {"1,2,3", "x"}} {
		t.Run(name, func(t *testing.T) {
			c := Defaults()
			a := c.Agents["omp"]
			a.Screen.PlaceholderColors = tc
			c.Agents["omp"] = a
			if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "placeholder_colors") {
				t.Fatalf("err %v", err)
			}
		})
	}
}

func TestAgentSubmitDelay(t *testing.T) {
	load := func(file string, vars map[string]string) (Config, error) {
		vars["HOME"] = "/h"
		return Load(testEnv(vars, map[string]string{xdgFile: file}))
	}
	d := Defaults()
	if got := d.Agents["codex"].SubmitDelay; got == nil || *got != Duration(2*time.Second) {
		t.Errorf("codex default %v", got)
	}
	if got := d.Agents["claude"].SubmitDelay; got != nil {
		t.Errorf("claude default %v, want unset", *got)
	}
	cfg, err := load("[agents.codex]\nsubmit_delay = \"3s\"\n[agents.claude]\nsubmit_delay = \"0s\"\n", map[string]string{})
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Agents["codex"].SubmitDelay; got == nil || *got != Duration(3*time.Second) {
		t.Errorf("user codex %v", got)
	}
	if got := cfg.Agents["claude"].SubmitDelay; got == nil || *got != 0 {
		t.Errorf("explicit 0s on claude: %v, want set to zero", got)
	}
	cfg, err = load("", map[string]string{"REX_AGENTS_AGENTS_CODEX_SUBMIT_DELAY": "4s"})
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Agents["codex"].SubmitDelay; got == nil || *got != Duration(4*time.Second) {
		t.Errorf("env codex %v", got)
	}
	_, err = load("[agents.claude]\nsubmit_delay = \"-1s\"\n", map[string]string{})
	if err == nil || !strings.Contains(err.Error(), "agents.claude.submit_delay") {
		t.Errorf("negative: %v", err)
	}
}

func TestRenderOmitsAnUnsetSubmitDelay(t *testing.T) {
	text, err := Render(Defaults())
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Agents map[string]map[string]any `toml:"agents"`
	}
	if _, err := toml.Decode(text, &out); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"claude", "omp"} {
		if v, ok := out.Agents[n]["submit_delay"]; ok {
			t.Errorf("agents.%s prints submit_delay = %v", n, v)
		}
	}
	if out.Agents["codex"]["submit_delay"] != "2s" {
		t.Errorf("codex prints %v", out.Agents["codex"]["submit_delay"])
	}
}

func TestChildEnvNamesTheFileThisConfigCameFrom(t *testing.T) {
	environ := []string{"REX_AGENTS_HOST_NAME=laptop", "HOME=/h"}
	for files, want := range map[string]string{xdgFile: xdgFile, "": os.DevNull} {
		fs := map[string]string{}
		if files != "" {
			fs[files] = "version = 1\n"
		}
		cfg, err := Load(testEnv(map[string]string{"HOME": "/h"}, fs))
		if err != nil {
			t.Fatal(err)
		}
		got := cfg.ChildEnv(environ)
		if !reflect.DeepEqual(got, map[string]string{"REX_AGENTS_HOST_NAME": "laptop", "REX_AGENTS_CONFIG": want}) {
			t.Errorf("file %q: %v", files, got)
		}
	}
}
