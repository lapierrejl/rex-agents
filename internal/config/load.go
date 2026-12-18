package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/paths"
)

const (
	envPrefix  = "REX_AGENTS_"
	envFileVar = "REX_AGENTS_CONFIG"
)

// Env is how the loader reads the environment, so tests need no real one.
type Env struct {
	Lookup   func(key string) (string, bool)
	ReadFile func(path string) ([]byte, error)
}

// OSEnv reads the real environment and filesystem.
func OSEnv() Env { return Env{Lookup: os.LookupEnv, ReadFile: os.ReadFile} }

func (e Env) getenv(k string) string { v, _ := e.Lookup(k); return v }

// Load applies the defaults, then the config file, then the environment, and
// validates the result. A missing file at the XDG path is fine; a file named
// by REX_AGENTS_CONFIG must exist.
func Load(env Env) (Config, error) {
	cfg := Defaults()
	path, explicit := env.getenv(envFileVar), true
	if path == "" {
		var err error
		if path, err = paths.ConfigFile(env.getenv); err != nil {
			return cfg, err
		}
		explicit = false
	}
	data, err := env.ReadFile(path)
	switch {
	case err == nil:
		if cfg, err = decode(data, cfg); err != nil {
			return cfg, fmt.Errorf("%s: %w", path, err)
		}
		if cfg.File, err = filepath.Abs(path); err != nil {
			return cfg, err
		}
	case errors.Is(err, fs.ErrNotExist) && !explicit:
	default:
		return cfg, fmt.Errorf("read config %s: %w", path, err)
	}
	if err := applyEnv(reflect.ValueOf(&cfg).Elem(), envPrefix, env.Lookup, false); err != nil {
		return cfg, err
	}
	return cfg, cfg.Validate()
}

// file is what decode reads: the config, with each agent's table kept raw
// until its name is known to be built in.
type file struct {
	Config
	Agents map[string]toml.Primitive `toml:"agents"`
}

// decode lays a config file over base. An agent the file names keeps the base
// values for every key the file leaves out. A table for an agent base does not
// hold is never decoded, so nothing in it is checked, and is named in
// IgnoredAgents.
func decode(data []byte, base Config) (Config, error) {
	in := file{Config: base}
	md, err := toml.Decode(string(data), &in)
	if err != nil {
		return base, err
	}
	out := in.Config
	out.Agents = maps.Clone(base.Agents)
	for _, name := range slices.Sorted(maps.Keys(in.Agents)) {
		a, ok := out.Agents[name]
		if !ok {
			out.IgnoredAgents = append(out.IgnoredAgents, name)
			continue
		}
		var user Agent
		if err := md.PrimitiveDecode(in.Agents[name], &user); err != nil {
			return out, fmt.Errorf("agents.%s: %w", name, err)
		}
		overlay(reflect.ValueOf(&a).Elem(), reflect.ValueOf(user), md, []string{"agents", name})
		out.Agents[name] = a
	}
	var keys []string
	for _, k := range md.Undecoded() {
		if len(k) < 2 || k[0] != "agents" || !slices.Contains(out.IgnoredAgents, k[1]) {
			keys = append(keys, k.String())
		}
	}
	if len(keys) > 0 {
		return out, fmt.Errorf("unknown keys: %s", strings.Join(keys, ", "))
	}
	return out, nil
}

// overlay copies into dst each field of src that the file defined, whatever
// fields the struct has.
func overlay(dst, src reflect.Value, md toml.MetaData, path []string) {
	t := dst.Type()
	for i := 0; i < t.NumField(); i++ {
		tag, _, _ := strings.Cut(t.Field(i).Tag.Get("toml"), ",")
		p := append(append([]string{}, path...), tag)
		if dst.Field(i).Kind() == reflect.Struct {
			overlay(dst.Field(i), src.Field(i), md, p)
		} else if md.IsDefined(p...) {
			dst.Field(i).Set(src.Field(i))
		}
	}
}

var durationType = reflect.TypeOf(Duration(0))

// applyEnv overrides every key that has a REX_AGENTS_<SECTION>_<KEY> variable.
// Agents are named by their key: REX_AGENTS_AGENTS_CLAUDE_FLAGS. A field
// tagged env:"-", and everything under it, refuses its variable.
func applyEnv(v reflect.Value, prefix string, lookup func(string) (string, bool), refuse bool) error {
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		tag, _, _ := strings.Cut(t.Field(i).Tag.Get("toml"), ",")
		name := prefix + envName(tag)
		f := v.Field(i)
		refuse := refuse || t.Field(i).Tag.Get("env") == "-"
		switch {
		case f.Kind() == reflect.Map:
			keys := f.MapKeys()
			sort.Slice(keys, func(a, b int) bool { return keys[a].String() < keys[b].String() })
			for _, k := range keys {
				elem := reflect.New(f.Type().Elem()).Elem()
				elem.Set(f.MapIndex(k))
				if err := applyEnv(elem, name+"_"+envName(k.String())+"_", lookup, refuse); err != nil {
					return err
				}
				f.SetMapIndex(k, elem)
			}
		case f.Kind() == reflect.Struct:
			if err := applyEnv(f, name+"_", lookup, refuse); err != nil {
				return err
			}
		default:
			raw, ok := lookup(name)
			if !ok {
				continue
			}
			if refuse {
				return fmt.Errorf("%s is not read from the environment: set it in config.toml", name)
			}
			if err := setLeaf(f, raw); err != nil {
				return fmt.Errorf("%s=%q: %w", name, raw, err)
			}
		}
	}
	return nil
}

func envName(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z':
			return r - 'a' + 'A'
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			return r
		}
		return '_'
	}, s)
}

// setLeaf parses one variable. A list is a TOML array when it starts with "[",
// else comma-separated; an empty value is an empty list.
func setLeaf(f reflect.Value, raw string) error {
	switch {
	case f.Type() == durationType:
		d, err := time.ParseDuration(raw)
		if err != nil {
			return err
		}
		f.SetInt(int64(d))
	case f.Type() == reflect.PointerTo(durationType):
		d, err := time.ParseDuration(raw)
		if err != nil {
			return err
		}
		v := Duration(d)
		f.Set(reflect.ValueOf(&v))
	case f.Kind() == reflect.String:
		f.SetString(raw)
	case f.Kind() == reflect.Int:
		n, err := strconv.Atoi(raw)
		if err != nil {
			return err
		}
		f.SetInt(int64(n))
	case f.Kind() == reflect.Bool:
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return err
		}
		f.SetBool(b)
	case f.Kind() == reflect.Slice && f.Type().Elem().Kind() == reflect.String:
		var list []string
		switch {
		case strings.HasPrefix(strings.TrimSpace(raw), "["):
			var wrap struct {
				V []string `toml:"v"`
			}
			md, err := toml.Decode("v = "+raw, &wrap)
			if err != nil {
				return err
			}
			if extra := md.Undecoded(); len(extra) > 0 || len(md.Keys()) != 1 {
				return fmt.Errorf("a list value must be one TOML array, not %q", raw)
			}
			list = wrap.V
		case raw != "":
			list = strings.Split(raw, ",")
		}
		f.Set(reflect.ValueOf(list))
	default:
		return fmt.Errorf("unsupported type %s", f.Type())
	}
	return nil
}

// Render is the TOML that `config show` prints.
func Render(c Config) (string, error) {
	var b bytes.Buffer
	if err := toml.NewEncoder(&b).Encode(c); err != nil {
		return "", err
	}
	return b.String(), nil
}

// Rules is what core needs from the config.
func (c Config) Rules() core.Rules {
	states := func(in []string) []core.State {
		out := make([]core.State, len(in))
		for i, s := range in {
			out[i] = core.State(s)
		}
		return out
	}
	return core.Rules{
		Rest: c.Timing.Rest.Std(), MailGrace: c.Timing.MailGrace.Std(),
		WakeGap: c.Timing.WakeGap.Std(), StallWindow: c.Timing.StallWindow.Std(),
		QueueEntries: c.Limits.QueueEntries, QueueEntryBytes: c.Limits.QueueEntryBytes,
		MailBodyBytes: c.Limits.MailBodyBytes, MailSubjectBytes: c.Limits.MailSubjectBytes, WakeMaxSenders: c.Limits.WakeMaxSenders,
		WakeNameLen: c.Limits.WakeNameLen, OutboxMessages: c.Limits.OutboxMessages,
		RestStates: states(c.States.Rest), WorkingStates: states(c.States.Working), TurnEndStates: states(c.States.TurnEnd), NeverTypeStates: states(c.States.NeverType), TurnEndAs: core.State(c.States.TurnEndAs),
		TypeIntoGeneric: c.Watcher.TypeIntoGeneric, ReadCommand: c.Watcher.ReadCommand,
	}
}

// ChildEnv is what a rex-agents started for this one needs to read the same
// config wherever it runs: environ's REX_AGENTS_* variables, with
// REX_AGENTS_CONFIG naming c's file, or os.DevNull, an empty config, when c
// was read from none.
func (c Config) ChildEnv(environ []string) map[string]string {
	env := PrefixedEnv(environ)
	env[envFileVar] = c.File
	if c.File == "" {
		env[envFileVar] = os.DevNull
	}
	return env
}

// PrefixedEnv is the REX_AGENTS_* variables of an environment ("K=V" lines).
// The service and start-agent hand them on, so what they start reads the same
// configuration as they did.
func PrefixedEnv(environ []string) map[string]string {
	out := map[string]string{}
	for _, kv := range environ {
		if k, v, ok := strings.Cut(kv, "="); ok && strings.HasPrefix(k, envPrefix) {
			out[k] = v
		}
	}
	return out
}
