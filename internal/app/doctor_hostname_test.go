package app_test

import (
	"context"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/app"
	"github.com/lapierrejl/rex-agents/internal/config"
)

func TestHostNameCheckIsOKSetOrNot(t *testing.T) {
	for _, tc := range []struct {
		hostName string
		want     app.CheckResult
	}{
		{"here", app.CheckResult{Name: "host-name", Status: app.CheckOK, Detail: "host.name is here"}},
		{"", app.CheckResult{Name: "host-name", Status: app.CheckOK,
			Detail: "host.name is not set; a machine running rex-agents 0.6.0 or older needs it, set to its label for this machine"}},
	} {
		cfg := config.Defaults()
		cfg.Host.Name = tc.hostName
		if got := (app.HostNameCheck{Config: cfg}).Run(context.Background()); len(got) != 1 || got[0] != tc.want {
			t.Fatalf("got %+v, want %+v", got, tc.want)
		}
	}
}
