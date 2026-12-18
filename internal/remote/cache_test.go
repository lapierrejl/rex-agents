package remote

import (
	"encoding/json"
	"testing"
)

func TestAKeptMachineIsReadInTheStateItWasWritten(t *testing.T) {
	for _, tc := range []struct {
		json, written string
		want          KeptState
	}{
		{`{"id":"h","routes":[]}`, `{"id":"h","routes":[]}`, KeptOne},
		{`{"id":"h","routes":[],"state":"proven"}`, `{"id":"h","routes":[]}`, KeptOne},
		{`{"id":"h","routes":[],"state":"shared"}`, `{"id":"h","routes":[],"state":"shared"}`, KeptShared},
	} {
		var c CachedMachine
		if err := json.Unmarshal([]byte(tc.json), &c); err != nil || c.State != tc.want {
			t.Errorf("%s: state %v, %v; want %v", tc.json, c.State, err, tc.want)
		}
		out, err := json.Marshal(c)
		if err != nil || string(out) != tc.written {
			t.Errorf("%s written as %s, %v", tc.json, out, err)
		}
	}
	var c CachedMachine
	if err := json.Unmarshal([]byte(`{"id":"h","routes":[],"state":"lost"}`), &c); err == nil {
		t.Error("a state this build does not know was read")
	}
}
