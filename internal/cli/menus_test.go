package cli_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/cli"
	"github.com/lapierrejl/rex-agents/internal/config"
)

func TestMenusPrintWithABrokenConfigFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("version = [broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REX_AGENTS_CONFIG", path)
	if _, err := config.Load(config.OSEnv()); err == nil {
		t.Fatal("the config file is not broken")
	}
	root := cli.NewRoot(func() (cli.Deps, error) {
		_, err := config.Load(config.OSEnv())
		return cli.Deps{}, err
	}, "return { 'the menus' }\n")
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"menus", "print"})
	if err := root.Execute(); err != nil || out.String() != "return { 'the menus' }\n" {
		t.Fatalf("%v, %q", err, out.String())
	}
}
