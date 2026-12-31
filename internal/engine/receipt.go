package engine

// The receipt of a checked version (package receipt): made here, on the host, after every run of the gate, from git and the
// check results, and kept in the job's records.

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/hexaship/hexaship/internal/check"
	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/receipt"
)

const receiptEvent = "receipt"

// ReceiptOf is the receipt kept for version head, or nil when the latest run of the checks left none for it.
func ReceiptOf(events []core.Event, head string) *receipt.Receipt {
	var out *receipt.Receipt
	for _, ev := range events {
		switch ev.Kind {
		case checkEvent:
			out = nil
		case receiptEvent:
			var r receipt.Receipt
			if out = nil; json.Unmarshal([]byte(ev.Text), &r) == nil && r.Head == head && head != "" {
				out = &r
			}
		}
	}
	return out
}

// sentBackEvent records one version that failed the review or the checks and went back to the builder. Only the gate writes
// it: a person's own retry is not one.
const sentBackEvent = "sent-back"

type sentBack struct {
	Head string `json:"head"`
	Why  string `json:"why"`
}

func (e *Engine) keepSentBack(ctx context.Context, id, head, why string) error {
	b, err := json.Marshal(sentBack{head, why})
	if err != nil {
		return err
	}
	// Kept even when the job is being stopped: it happened.
	return e.Store.AddEvent(context.WithoutCancel(ctx), core.Event{JobID: id, At: e.now(), Kind: sentBackEvent, Text: string(b)})
}

// sentBacks is what failed on the way to passed, once for each version that went back, oldest first. passed itself never
// counts: a version that passes as it is was not fixed. It starts over when the person's retry reaches the builder after
// another version had passed: what failed before that pass is not about what they asked for next. A check run again because
// the main branch moved starts nothing over.
//
// Should a run ever lose its hold on a job while it still works, two gates can record rows for it. A version both send back
// counts once; versions only one of them made each count.
func sentBacks(events []core.Event, passed string) []string {
	var out []string
	seen := map[string]bool{}
	earlier := "" // the last version that passed so far
	for _, ev := range events {
		switch {
		case ev.Kind == headEvent:
			earlier = ev.Text
		case ev.Kind == "retry" && earlier != "" && earlier != passed: // only RetryAs writes it
			out, seen = nil, map[string]bool{}
		}
		var s sentBack
		if ev.Kind == sentBackEvent && json.Unmarshal([]byte(ev.Text), &s) == nil && s.Head != passed && !seen[s.Head] {
			seen[s.Head] = true
			out = append(out, s.Why)
		}
	}
	return out
}

// modelEvent records the tool and model of a builder run, "builder claude (model)", and profileEvent the name of its soul,
// "builder Small diffs", for the receipt.
const (
	modelEvent   = "model"
	profileEvent = "profile"
	builderSaid  = "builder "
)

// testDelta compares the tests of head with those of the main branch commit it contains, and what runs them, from the
// profile's test command. listed is false when the job's copy could not be made to hold head.
func (e *Engine) testDelta(ctx context.Context, j *core.Job, prof core.Profile, head string, listed bool) receipt.Delta {
	if !listed {
		return receipt.Delta{Unknown: "the job's copy does not hold the checked version"}
	}
	return receipt.CompareVersion(prof.Test, receipt.Reader{
		Base: func(name string) ([]byte, error) { return e.Work.ReadBase(ctx, j.RepoDir, j.Base, name) },
		Changes: func(want func(string) bool) ([]receipt.Change, error) {
			return e.Work.Changes(ctx, j.WorkDir, e.baseSHA(ctx, j.ID), head, want)
		},
		Failed: func(err error) { e.note(ctx, j.ID, "info", "could not compare the tests: "+err.Error()) },
	})
}

// makeReceipt writes down what was and was not checked on head, with the test delta. res is the gate run that ended on it.
func (e *Engine) makeReceipt(ctx context.Context, j *core.Job, prof core.Profile, res core.GateResult, head string, listed bool) receipt.Receipt {
	r := receipt.Receipt{Head: head, Delta: e.testDelta(ctx, j, prof, head, listed)}
	// The models are the ones the runs were told to use, recorded when they ran; settings may have changed since.
	r.Builder, r.BuilderProfile = res.Builder, res.BuilderProfile
	if r.Builder == "" {
		for _, ev := range e.events(ctx, j.ID) {
			if text, ok := strings.CutPrefix(ev.Text, builderSaid); ev.Kind == modelEvent && ok {
				r.Builder, r.BuilderProfile = text, ""
			} else if ok && ev.Kind == profileEvent {
				r.BuilderProfile = text
			}
		}
	}
	if r.Builder == "" {
		r.Builder = "not known: no builder run was recorded"
	}
	r.Reviewer = res.Reviewer
	if res.Head == head {
		r.Review = res.Review
	}
	if r.Reviewer == "" || r.Review == "" {
		r.Reviewer, r.Review = "none: no review ran on this version", ""
	} else {
		r.ReviewerProfile = res.ReviewerProfile
		r.Reviewer += reviewedBy(r.Builder, r.Reviewer)
	}

	cr, err := check.ReadResult(e.checksDir(j.ID))
	if err != nil || cr.Head != head {
		r.NotChecked = []string{"No check ran on this version."}
	} else {
		ran := func(name, status string, seconds float64, none string) {
			switch status {
			case "passed", "failed":
				r.Checks = append(r.Checks, receipt.Check{Name: name, Status: status, Seconds: seconds})
			case "not_tested":
				r.NotChecked = append(r.NotChecked, receipt.NotRun+name)
			default:
				r.NotChecked = append(r.NotChecked, none)
			}
		}
		ran("the build", cr.Build, cr.BuildSeconds, "No build step is set up for this repo, so nothing was built.")
		ran("the repo's own tests", cr.Tests, cr.TestSeconds, "No tests of the repo's own were run.")
		// By what the settings say, not by what the result holds: a check that ended early leaves no migrations result, and
		// that is not "no migrate command".
		switch {
		case prof.Migrate == "":
			r.NotChecked = append(r.NotChecked, "Database migrations were not checked: the check settings name no migrate command. Add `migrate` to .hexaship.json to check them.")
		case len(cr.Migrations) == 0:
			r.NotChecked = append(r.NotChecked, receipt.NotRun+"migrations, the check: the check recorded no result for them")
		}
		for _, m := range cr.Migrations {
			if m.Status == "passed" || m.Status == "failed" {
				r.Checks = append(r.Checks, receipt.Check{Name: m.Name, Status: m.Status, Seconds: m.Seconds})
			} else {
				r.NotChecked = append(r.NotChecked, receipt.NotRun+m.Name+": "+m.Reason)
			}
		}
		for _, s := range cr.Scenarios {
			if s.Status == "passed" || s.Status == "failed" {
				r.Checks = append(r.Checks, receipt.Check{Name: s.Name, Status: s.Status, Seconds: s.Seconds})
			} else {
				r.NotChecked = append(r.NotChecked, receipt.NotRun+s.Name+": "+s.Reason)
			}
		}
		if len(cr.Scenarios) == 0 {
			r.NotChecked = append(r.NotChecked, "No page was opened in a browser.")
		}
	}

	if res.Passed && res.Head == head {
		r.SentBack = sentBacks(e.events(ctx, j.ID), head)
	}

	r.ReRun = []string{"hexaship retry " + j.ID + "  (checks it again, in boxes)"}
	if own := ownCommands(prof); own != "" {
		r.ReRun = append(r.ReRun, "By hand, in a fresh clone (this runs the change's code on your computer, outside a box): git checkout "+
			head+" && "+own)
	}
	return r
}

// ownCommands is the repo's build and test commands as one line, with a fresh private folder where the build writes {out}.
func ownCommands(prof core.Profile) string {
	var own []string
	out := false
	for _, c := range []string{prof.Build, prof.Test} {
		if c != "" {
			out = out || strings.Contains(c, "{out}")
			own = append(own, strings.ReplaceAll(c, "{out}", `"$out"`))
		}
	}
	if len(own) == 0 {
		return ""
	}
	if out {
		own = append([]string{"out=$(mktemp -d)"}, own...)
	}
	return strings.Join(own, " && ")
}

func (e *Engine) keepReceipt(ctx context.Context, id string, r receipt.Receipt) {
	b, err := json.Marshal(r)
	if err == nil {
		err = e.Store.AddEvent(ctx, core.Event{JobID: id, At: e.now(), Kind: receiptEvent, Text: string(b)})
	}
	if err != nil {
		e.note(ctx, id, "info", "The receipt could not be saved: "+err.Error())
	}
}

// reviewedBy says plainly how the reviewer, as the receipt names it ("claude (model)"), stands to the builder: empty when it
// is another tool.
func reviewedBy(builder, reviewer string) string {
	switch {
	case !sameTool(builder, reviewer):
		return ""
	case builder == reviewer:
		return " (the same tool and model as the builder: it reviewed its own work)"
	}
	return " (the same tool as the builder, on a different model)"
}

// independent says a reviewer other than the builder looked at the work: another tool, or the same tool on another model.
func independent(builder, reviewer string) bool {
	known := func(s string) bool {
		t, _, _ := strings.Cut(s, " ")
		return t == "claude" || t == "codex"
	}
	return known(builder) && known(reviewer) && builder != reviewer
}

// sameTool says the builder and reviewer, as the receipt names them ("claude (model)"), are the same tool.
func sameTool(builder, reviewer string) bool {
	b, _, _ := strings.Cut(builder, " ")
	r, _, _ := strings.Cut(reviewer, " ")
	return (b == "claude" || b == "codex") && b == r
}
