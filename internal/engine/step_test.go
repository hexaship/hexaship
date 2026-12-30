package engine_test

import (
	"testing"
	"time"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/engine"
)

func TestDoing(t *testing.T) {
	at := func(n int) time.Time { return time.Unix(int64(n), 0) }
	history := []core.Event{
		{At: at(1), Kind: "state", Text: "checking"},
		{At: at(2), Kind: "step", Text: "Running the checks"},
		{At: at(3), Kind: "state", Text: "needs_you (approval): Checked."},
		{At: at(4), Kind: "step", Text: "Checking the pull request"},
		{At: at(5), Kind: "state", Text: "merging"},
	}
	for name, c := range map[string]struct {
		state  core.State
		events []core.Event
		text   string
		since  int
	}{
		"a step while checking":      {core.Checking, history[:2], "Running the checks", 2},
		"a result is no step":        {core.Checking, append(history[:2:2], core.Event{At: at(6), Kind: "gate", Text: "The checks passed"}), "Running the checks", 2},
		"a state just entered":       {core.Merging, history, "Merging", 5},
		"a step in it":               {core.Merging, append(history[:5:5], core.Event{At: at(6), Kind: "step", Text: "Reading"}), "Reading", 6},
		"another message is no step": {core.Merging, append(history[:5:5], core.Event{At: at(6), Kind: "info", Text: "Note"}), "Merging", 5},
		"checking again":             {core.Checking, append(history[:5:5], core.Event{At: at(6), Kind: "state", Text: "checking: The main branch moved."}), "Checking", 6},
		"no history":                 {core.Checking, nil, "", 0},
	} {
		text, since := engine.Doing(c.state, c.events)
		if text != c.text || c.since != 0 && !since.Equal(at(c.since)) || c.since == 0 && !since.IsZero() {
			t.Errorf("%s: %q since %v", name, text, since)
		}
	}
}
