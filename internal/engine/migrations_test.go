package engine_test

import (
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/check"
	"github.com/hexaship/hexaship/internal/engine"
	"github.com/hexaship/hexaship/internal/engine/enginetest"
)

func receiptText(t *testing.T, h *enginetest.H, r *check.Result) string {
	t.Helper()
	passes(t, h, r)
	j := advance(t, h, start(t, h).ID)
	evs, _ := h.Store.Events(ctx, j.ID)
	rc := engine.ReceiptOf(evs, j.Head)
	if rc == nil {
		t.Fatal("no receipt")
	}
	return rc.Text()
}

// Each migrations step is a line of the job's receipt: the passed and failed ones are checks, the ones that did not run are
// listed as not tested with their reason.
func TestMigrationsAreLinesOfTheReceipt(t *testing.T) {
	r := clean()
	r.Migrate = "not_tested"
	r.Migrations = []check.Migration{
		{Name: "migrations, main's migrate on an empty database (make db)", Status: "passed", Seconds: 2},
		{Name: "migrations, the change's migrate run a second time (make db)", Status: "failed", Reason: "it failed"},
		{Name: "migrations, rollback", Status: "not_tested", Reason: "the settings name no rollback command"},
	}
	got := receiptText(t, enginetest.New(t), r)
	for _, w := range []string{"PASS  migrations, main's migrate on an empty database (make db)", "FAIL  migrations, the change's migrate run a second time (make db)",
		"NOT TESTED  migrations, rollback: the settings name no rollback command"} {
		if !strings.Contains(got, w) {
			t.Errorf("no %q in\n%s", w, got)
		}
	}
	if strings.Contains(got, "Database migrations were not checked") {
		t.Errorf("said not checked, but it ran:\n%s", got)
	}
}

// A repo with no migrate command is told so, and the line is not one that blocks it.
func TestNoMigrateCommandIsOnTheReceiptAsNotChecked(t *testing.T) {
	for _, migrate := range []string{"", "none"} {
		r := clean()
		r.Migrate = migrate
		got := receiptText(t, enginetest.New(t), r)
		if !strings.Contains(got, "Database migrations were not checked: the check settings name no migrate command.") || strings.Contains(got, "migrations, ") {
			t.Errorf("%q:\n%s", migrate, got)
		}
	}
}
