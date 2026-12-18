package rex

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/lapierrejl/rex-agents/internal/backend"
)

//go:embed menus.lua
var menusScript string

//go:embed loader.lua
var loaderScript string

// MenuScript is the agent menus, as the installed loader expects them printed.
func MenuScript() string { return menusScript }

// MenuFile writes the loader of rex-agents' actions where Rex's init.lua can
// require it.
type MenuFile struct {
	Getenv func(string) string
	Home   func() (string, error)
	// Write replaces the file at path, making its folder.
	Write func(path string, data []byte) error
}

var _ backend.MenuFile = MenuFile{}

// Install writes rex-agents.lua beside init.lua, over nothing but a file it
// wrote before.
func (m MenuFile) Install(_ context.Context, program, rexBinary string, env map[string]string) (string, error) {
	dir, err := m.dir()
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, "rex-agents.lua")
	marker, _, _ := strings.Cut(loaderScript, "\n")
	old, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return "", err
	case !strings.HasPrefix(string(old), marker+"\n"):
		return "", fmt.Errorf("%s was not written by rex-agents menus install: move it aside and run this again", path)
	}
	filled := strings.NewReplacer(`"@PROGRAM@"`, luaString(program), `"@REX_DIR@"`, luaString(filepath.Dir(rexBinary)), `"@ENV@"`, luaTable(env)).Replace(loaderScript)
	return path, m.Write(path, []byte(filled))
}

// dir is the folder Rex reads init.lua from.
func (m MenuFile) dir() (string, error) {
	if f := m.Getenv("REX_CONFIG"); f != "" {
		abs, err := filepath.Abs(f)
		return filepath.Dir(abs), err
	}
	if x := m.Getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "rex"), nil
	}
	home, err := m.Home()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "rex"), nil
}

// luaTable is m as a Lua table constructor.
func luaTable(m map[string]string) string {
	var b strings.Builder
	b.WriteString("{")
	for _, k := range slices.Sorted(maps.Keys(m)) {
		fmt.Fprintf(&b, " [%s] = %s,", luaString(k), luaString(m[k]))
	}
	b.WriteString(" }")
	return b.String()
}

// luaString is s as a Lua string literal.
func luaString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, c := range []byte(s) {
		switch {
		case c == '"' || c == '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		case c < 0x20 || c == 0x7f:
			fmt.Fprintf(&b, "\\%03d", c)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}
