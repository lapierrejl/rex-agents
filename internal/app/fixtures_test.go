package app

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/backend/rex"
)

// dialog is a screen and status record recorded from a real dialog
// (agent/testdata).
func dialog(t *testing.T, name string) (backend.Screen, *backend.StatusRecord) {
	t.Helper()
	b, err := os.ReadFile("../agent/testdata/" + name + ".vt")
	if err != nil {
		t.Fatal(err)
	}
	var rec *backend.StatusRecord
	if sb, err := os.ReadFile("../agent/testdata/" + name + "_status.json"); err == nil {
		var r struct {
			Records []struct{ ID, State, Kind, App, Msg string }
		}
		if err := json.Unmarshal(sb, &r); err != nil {
			t.Fatalf("%s status: %v", name, err)
		}
		if len(r.Records) > 0 {
			x := r.Records[0]
			rec = &backend.StatusRecord{ID: x.ID, State: x.State, Kind: x.Kind, App: x.App, Msg: x.Msg}
		}
	}
	return rex.ParseVT(string(b)), rec
}

func screenFixture(t *testing.T, path string) backend.Screen {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return rex.ParseVT(string(b))
}
