package cli_test

import (
	"io/fs"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
	"github.com/spf13/cobra"

	"github.com/lapierrejl/rex-agents/internal/cli"
	"github.com/lapierrejl/rex-agents/internal/config"
)

const (
	guidePath   = "../../docs/GUIDE.md"
	examplePath = "../../docs/config.example.toml"
)

// TestGuideNamesEveryCommandAndKey fails when docs/GUIDE.md has no table row
// for a command that --help lists or for a config key, so the guide grows with
// the CLI.
func TestGuideNamesEveryCommandAndKey(t *testing.T) {
	b, err := os.ReadFile(guidePath)
	if err != nil {
		t.Fatal(err)
	}
	if missing := missingFromGuide(string(b)); len(missing) > 0 {
		t.Errorf("%s has no table row for:\n  %s", guidePath, strings.Join(missing, "\n  "))
	}
}

// TestGuideCheckSeesAnOmission proves the check above fails on a lost row even
// when the name is still mentioned elsewhere: queue's subcommands and examples,
// and timing.rest in the States table, stay in the guide.
func TestGuideCheckSeesAnOmission(t *testing.T) {
	b, err := os.ReadFile(guidePath)
	if err != nil {
		t.Fatal(err)
	}
	var kept []string
	for _, line := range strings.Split(string(b), "\n") {
		if !strings.HasPrefix(line, "| `rex-agents queue -w") && !strings.HasPrefix(line, "| `timing.rest` | How long") {
			kept = append(kept, line)
		}
	}
	got := missingFromGuide(strings.Join(kept, "\n"))
	want := []string{"`rex-agents queue`", "`timing.rest`"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("missing = %q, want %q", got, want)
	}
}

// missingFromGuide is each command, as `rex-agents <path>`, and each config
// key, as `key` with map keys written <name>, that has no row in guide's
// tables. A row's first cell names it: a command row's command is the deepest
// subcommand its words reach, and a group with no action of its own is
// covered by a row for any command under it. Key rows count only under the
// "### Keys" heading, since other tables also start rows with a key.
func missingFromGuide(guide string) []string {
	root := cli.NewRoot(nil, "")
	root.InitDefaultHelpCmd()
	root.InitDefaultCompletionCmd()
	rowed := map[string]bool{}
	inKeys := false
	for _, line := range strings.Split(guide, "\n") {
		if strings.HasPrefix(line, "#") {
			inKeys = line == "### Keys" || inKeys && !strings.HasPrefix(line, "## ")
		}
		cell, ok := firstCell(line)
		if !ok {
			continue
		}
		words := strings.Fields(cell)
		if len(words) == 0 || words[0] != "rex-agents" {
			if inKeys {
				rowed[cell] = true
			}
			continue
		}
		c := root
		for _, w := range words[1:] {
			sub := subcommand(c, w)
			if sub == nil {
				break
			}
			c = sub
		}
		if c == root {
			continue
		}
		rowed["rex-agents "+cmdPath(c)] = true
		for p := c.Parent(); p != root && !p.Runnable(); p = p.Parent() {
			rowed["rex-agents "+cmdPath(p)] = true
		}
	}
	var missing []string
	for _, path := range commandPaths(root, "") {
		if !rowed["rex-agents "+path] {
			missing = append(missing, "`rex-agents "+path+"`")
		}
	}
	for _, key := range configKeys(reflect.TypeFor[config.Config](), "") {
		if !rowed[key] {
			missing = append(missing, "`"+key+"`")
		}
	}
	return missing
}

// firstCell is the code span that opens a table row, as in "| `x y` | ...".
func firstCell(line string) (string, bool) {
	rest, ok := strings.CutPrefix(line, "| `")
	if !ok {
		return "", false
	}
	cell, _, ok := strings.Cut(rest, "`")
	return cell, ok
}

func subcommand(c *cobra.Command, name string) *cobra.Command {
	for _, sub := range c.Commands() {
		if sub.Name() == name {
			return sub
		}
	}
	return nil
}

// cmdPath is c's path below the root, as commandPaths writes it.
func cmdPath(c *cobra.Command) string {
	_, path, _ := strings.Cut(c.CommandPath(), " ")
	return path
}

// TestConfigExampleNamesEveryKey fails when docs/config.example.toml has no
// setting line for a config key.
func TestConfigExampleNamesEveryKey(t *testing.T) {
	md, err := toml.Decode(uncommented(t), &map[string]any{})
	if err != nil {
		t.Fatalf("%s, uncommented: %v", examplePath, err)
	}
	got := map[string]bool{}
	for _, k := range md.Keys() {
		parts := append([]string(nil), k...)
		if len(parts) > 1 && (parts[0] == "hosts" || parts[0] == "agents") {
			parts[1] = "<name>"
		}
		got[strings.Join(parts, ".")] = true
	}
	for _, key := range configKeys(reflect.TypeFor[config.Config](), "") {
		if !got[key] {
			t.Errorf("%s has no setting for %s", examplePath, key)
		}
	}
}

// TestConfigExampleLoads runs the example, every setting uncommented, through
// the tool's own loader and validation.
func TestConfigExampleLoads(t *testing.T) {
	text := uncommented(t)
	cfg, err := config.Load(config.Env{
		Lookup: func(k string) (string, bool) {
			if k == "REX_AGENTS_CONFIG" {
				return examplePath, true
			}
			return "", false
		},
		ReadFile: func(p string) ([]byte, error) {
			if p != examplePath {
				return nil, fs.ErrNotExist
			}
			return []byte(text), nil
		},
	})
	if err != nil {
		t.Fatalf("%s, uncommented: %v", examplePath, err)
	}
	if cfg.Host.Name == "" {
		t.Errorf("host.name is empty: the example's settings were not uncommented")
	}
}

// uncommented is the example with every setting line's leading "#" removed.
// A setting is "#" followed by no space; a note is "# " or a bare "#".
func uncommented(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(examplePath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(b), "\n")
	for i, l := range lines {
		if len(l) > 1 && l[0] == '#' && l[1] != ' ' && l[1] != '#' {
			lines[i] = l[1:]
		}
	}
	return strings.Join(lines, "\n")
}

// commandPaths are the commands --help lists, at every level: hidden ones
// and the completion script's per-shell subcommands are left out.
func commandPaths(c *cobra.Command, prefix string) []string {
	var out []string
	for _, sub := range c.Commands() {
		if !sub.IsAvailableCommand() && sub.Name() != "help" {
			continue
		}
		path := strings.TrimSpace(prefix + " " + sub.Name())
		out = append(out, path)
		if sub.Name() != "completion" {
			out = append(out, commandPaths(sub, path)...)
		}
	}
	return out
}

// configKeys are the dotted TOML keys of t's leaves; a map is one entry
// whose key is written <name>.
func configKeys(t reflect.Type, prefix string) []string {
	var out []string
	for i := 0; i < t.NumField(); i++ {
		tag, _, _ := strings.Cut(t.Field(i).Tag.Get("toml"), ",")
		if tag == "" || tag == "-" {
			continue
		}
		key := tag
		if prefix != "" {
			key = prefix + "." + tag
		}
		ft := t.Field(i).Type
		if ft.Kind() == reflect.Map {
			key += ".<name>"
			ft = ft.Elem()
		}
		if ft.Kind() == reflect.Struct {
			out = append(out, configKeys(ft, key)...)
		} else {
			out = append(out, key)
		}
	}
	return out
}
