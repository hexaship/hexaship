package cli_test

import (
	"context"
	"slices"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
)

// Only the person's note rewrites the checks: at a terminal, or with their words. Inside a Hexaship agent, or with neither, it
// goes to the builder alone.
func TestRetryNoteRewritesChecksOnlyForThePerson(t *testing.T) {
	for name, c := range map[string]struct {
		env    []string
		tty    bool
		args   []string
		person bool
	}{
		"terminal":              {nil, true, []string{"retry", "ID", "--note", "x"}, true},
		"with their words":      {nil, false, []string{"retry", "ID", "--note", "x", "--said", "they said so"}, true},
		"no terminal, no words": {nil, false, []string{"retry", "ID", "--note", "x"}, false},
		"agent at a terminal":   {[]string{"HEXASHIP_AGENT=1"}, true, []string{"retry", "ID", "--note", "x"}, false},
		"agent with words":      {[]string{"HEXASHIP_AGENT=1"}, false, []string{"retry", "ID", "--note", "x", "--said", "they said so"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.h.Gate.On = func(context.Context, core.GateRequest, func(string)) (core.GateResult, error) {
				return core.GateResult{Step: "review", Reason: core.ReviewAsks + "Keep the old name?", Head: "head1ab"}, nil
			}
			id := r.job("another thing")
			r.envVar, r.tty = c.env, c.tty
			args := slices.Clone(c.args)
			args[1] = id
			r.code(0, args...)
			evs, _ := r.h.Eng.Store.Events(ctx, id)
			redo := slices.ContainsFunc(evs, func(e core.Event) bool { return e.Kind == "checknote" })
			told := slices.ContainsFunc(evs, func(e core.Event) bool { return e.Kind == "told" && e.Text == "x" })
			if redo != c.person || !told {
				t.Fatalf("checks rewrite %v (want %v), builder told %v", redo, c.person, told)
			}
		})
	}
}
