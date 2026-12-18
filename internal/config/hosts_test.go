package config

import (
	"reflect"
	"strings"
	"testing"
)

func loadFile(t *testing.T, file string, vars map[string]string) (Config, error) {
	t.Helper()
	all := map[string]string{"HOME": "/h"}
	for k, v := range vars {
		all[k] = v
	}
	return Load(testEnv(all, map[string]string{xdgFile: file}))
}

func TestHostsFromTheFile(t *testing.T) {
	c, err := loadFile(t, `[host]
name = "linuxbox"
[hosts.mac]
server = "mac.example.ts.net"
[hosts.box]
server = "ssh://box"
program = ["/opt/bin/rex-agents", "--quiet"]
`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.Host.Name != "linuxbox" {
		t.Fatalf("host.name = %q", c.Host.Name)
	}
	if got := c.HostNames(); !reflect.DeepEqual(got, []string{"box", "mac"}) {
		t.Fatalf("HostNames = %q", got)
	}
	entries := c.Entries(nil)
	if len(entries) != 2 {
		t.Fatalf("Entries = %+v", entries)
	}
	box, mac := entries[0], entries[1]
	if !reflect.DeepEqual(mac, Host{Name: "mac", Server: "mac.example.ts.net", Program: []string{"rex-agents"}}) {
		t.Fatalf("mac = %+v", mac)
	}
	if !reflect.DeepEqual(box.Program, []string{"/opt/bin/rex-agents", "--quiet"}) {
		t.Fatalf("box.program = %q", box.Program)
	}
}

func TestEntriesTakeHostsThenLabelsKeepingTheCaseAsWritten(t *testing.T) {
	c, err := loadFile(t, "[remote]\nprogram = [\"ra\"]\n[hosts.Mac]\nserver = \"mac.example.ts.net\"\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	got := c.Entries([]string{"mac", "Studio"})
	want := []Host{
		{Name: "Mac", Server: "mac.example.ts.net", Program: []string{"ra"}},
		{Name: "Studio", Server: "Studio", Program: []string{"ra"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Entries = %+v, want %+v", got, want)
	}
}

func TestEntriesIgnoreLabelsNoMachineCouldBeNamed(t *testing.T) {
	c, err := loadFile(t, "[host]\nname = \"linuxbox\"\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	labels := []string{"local", "Local", "has space", strings.Repeat("a", 25)}
	if got := c.Entries(labels); len(got) != 0 {
		t.Fatalf("Entries = %+v, want none", got)
	}
}

func TestHostsAreRefused(t *testing.T) {
	long := strings.Repeat("a", 25)
	for name, tc := range map[string]struct {
		file    string
		vars    map[string]string
		wantErr string
	}{
		"a space in host.name":                       {file: "[host]\nname = \"linux box\"\n", wantErr: "host.name"},
		"a slash in host.name":                       {file: "[host]\nname = \"a/b\"\n", wantErr: "host.name"},
		"non-ASCII in host.name":                     {file: "[host]\nname = \"café\"\n", wantErr: "host.name"},
		"host.name over the limit":                   {file: "[host]\nname = \"" + long + "\"\n", wantErr: "host.name"},
		"a bad [hosts] key":                          {file: "[hosts.\"m@c\"]\nserver = \"x\"\n", wantErr: "hosts.m@c"},
		"a [hosts] entry with no server":             {file: "[hosts.mac]\nprogram = [\"rex-agents\"]\n", wantErr: "hosts.mac.server"},
		"a [hosts] program with an empty first word": {file: "[hosts.mac]\nserver = \"x\"\nprogram = [\"\", \"rex-agents\"]\n", wantErr: "hosts.mac.program"},
		"a [hosts] key equal to host.name": {
			file: "[host]\nname = \"linuxbox\"\n[hosts.linuxbox]\nserver = \"x\"\n", wantErr: "hosts.linuxbox is this machine's own host.name",
		},
		"a [hosts] key equal to host.name but for case": {
			file: "[host]\nname = \"linuxbox\"\n[hosts.LinuxBox]\nserver = \"x\"\n", wantErr: "hosts.LinuxBox is this machine's own host.name",
		},
		"two [hosts] keys that differ only by case": {
			file: "[hosts.mac]\nserver = \"x\"\n[hosts.MAC]\nserver = \"y\"\n", wantErr: "hosts.MAC and hosts.mac differ only by case",
		},
		"local as host.name":     {file: "[host]\nname = \"local\"\n", wantErr: `host.name "local" is reserved`},
		"local as a [hosts] key": {file: "[hosts.local]\nserver = \"x\"\n", wantErr: `hosts.local "local" is reserved`},
		"Local as host.name":     {file: "[host]\nname = \"Local\"\n", wantErr: `host.name "Local" is reserved`},
		"LOCAL as a [hosts] key": {file: "[hosts.LOCAL]\nserver = \"x\"\n", wantErr: `hosts.LOCAL "LOCAL" is reserved`},
		"an unknown [hosts] key": {file: "[hosts.mac]\nserver = \"x\"\nport = 1\n", wantErr: "hosts.mac.port"},
		"[hosts] from the environment": {
			file: "[hosts.mac]\nserver = \"x\"\n", vars: map[string]string{"REX_AGENTS_HOSTS_MAC_SERVER": "y"},
			wantErr: "REX_AGENTS_HOSTS_MAC_SERVER is not read from the environment",
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadFile(t, tc.file, tc.vars)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want it to mention %q", err, tc.wantErr)
			}
		})
	}
}

func TestHostNameAtTheLimitIsAccepted(t *testing.T) {
	name := "a._-" + strings.Repeat("Z9", 10)
	c, err := loadFile(t, "[host]\nname = \""+name+"\"\n", nil)
	if err != nil || c.Host.Name != name {
		t.Fatalf("%q %v", c.Host.Name, err)
	}
}
