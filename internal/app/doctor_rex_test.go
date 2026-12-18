package app_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/app"
	"github.com/lapierrejl/rex-agents/internal/backend/fake"
)

func TestRexCheck(t *testing.T) {
	be := fake.New()
	ok := app.RexCheck{Backend: be}.Run(context.Background())
	if want := []app.CheckResult{{Name: "rex", Status: app.CheckOK, Detail: "the Rex server answers"}}; !slices.Equal(ok, want) {
		t.Errorf("answering = %+v", ok)
	}
	be.SetPingErr(errors.New("connection refused"))
	got := app.RexCheck{Backend: be}.Run(context.Background())
	want := []app.CheckResult{{
		Name: "rex", Status: app.CheckFail, Detail: "the Rex server does not answer: connection refused",
		Fix: "start the Rex server; rex ls checks it (guide section 2, Prerequisites)",
	}}
	if !slices.Equal(got, want) {
		t.Errorf("not answering = %+v", got)
	}
}
