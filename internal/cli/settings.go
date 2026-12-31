package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"
	"time"

	"github.com/hexaship/hexaship/internal/boxsize"
	"github.com/hexaship/hexaship/internal/core"
)

func init() {
	register("settings", command{setup: func(fs *flag.FlagSet) func(context.Context, *App, bool) (int, error) {
		said := fs.String("said", "", "")
		return func(ctx context.Context, a *App, jsonOut bool) (int, error) { return a.settings(ctx, jsonOut, *said) }
	}})
}

// What switching it on means, in the words the person reads before their yes.
const approveForMeMeans = "Approve for me merges a job without asking you when every check passed, a reviewer other than the builder (another tool, or the same " +
	"tool on another model) found nothing, and the change " +
	"does not touch payments, sign-in, customer data, the pipeline, the database or Hexaship's own files, and no test was deleted or skipped and the test command is as it was. It goes by file names, " +
	"the plan and the repo's rules file, so it can miss some of these. It gives no review on GitHub: where the repo needs one, the job waits. " +
	"Everything else still waits for your yes."

const notRecorded = "Approve for me is off: config.json says it is on, but there is no record of you switching it on. " +
	"Switch it on with `hexaship settings approve-for-me on`."

// forMe is the setting in config.json and whether it counts: the newest switch in the records must be this very "on".
func (a *App) forMe(ctx context.Context) (core.ApproveForMe, bool) {
	s := core.ReadSettings().ApproveForMe
	r, ok := a.Eng.Store.(core.Recorder)
	if !ok {
		return s, false
	}
	records, err := r.Records(ctx)
	return s, err == nil && s.Recorded(records)
}

func approveForMeText(s core.ApproveForMe, on bool) string {
	if !on {
		if s.On {
			return notRecorded
		}
		return "Approve for me is off: every job waits for your yes."
	}
	return fmt.Sprintf("Approve for me is on, switched on %s with the words %q. Switch it off with `hexaship settings approve-for-me off`.", s.Date, s.Said)
}

func (a *App) settings(ctx context.Context, jsonOut bool, said string) (int, error) {
	if len(a.pos) > 0 && a.pos[0] == "approvals" {
		a.pos = a.pos[1:]
		return a.approvals(ctx, jsonOut, said)
	}
	if len(a.pos) > 0 && a.pos[0] == "roles" {
		a.pos = a.pos[1:]
		return a.rolesSetting(ctx, jsonOut)
	}
	if len(a.pos) > 0 && a.pos[0] == boxsize.Setting {
		a.pos = a.pos[1:]
		return a.memorySetting(jsonOut)
	}
	if len(a.pos) > 0 && a.pos[0] == "merge-watch" {
		a.pos = a.pos[1:]
		return a.mergeWatchSetting(jsonOut)
	}
	if len(a.pos) > 0 && a.pos[0] == "health-url" {
		a.pos = a.pos[1:]
		return a.healthSetting(ctx, jsonOut)
	}
	const how = "Write: hexaship settings roles, hexaship settings " + boxsize.Setting + " [<MB>|auto], hexaship settings merge-watch [<minutes>|off], hexaship settings health-url [<owner/repo>] [<url>|off], hexaship settings approve-for-me [on|off], or hexaship settings approvals [on|off]."
	if len(a.pos) > 2 || len(a.pos) > 0 && a.pos[0] != "approve-for-me" || len(a.pos) == 2 && a.pos[1] != "on" && a.pos[1] != "off" {
		return 2, usageError(how)
	}
	if len(a.pos) < 2 {
		s, on := a.forMe(ctx)
		if jsonOut {
			a.printJSON(map[string]any{"approve_for_me": map[string]any{"on": on, "said": s.Said, "date": s.Date}})
			return 0, nil
		}
		fmt.Fprintln(a.Out, approveForMeText(s, on))
		return 0, nil
	}
	if a.pos[1] == "off" { // taking a permission away is anyone's, and takes effect at once
		// The record first: from then on it is off, whatever config.json holds or later gets back.
		if err := a.recordSetting(ctx, core.RecordForMeOff, a.who(said), "switched off", time.Now()); err != nil {
			return 1, fmt.Errorf("Approve for me could not be switched off: %w. `hexaship stop --all` stops every merge at once.", err)
		}
		if err := core.SaveApproveForMe(nil); err != nil {
			return 1, fmt.Errorf("Approve for me is off, but config.json could not be rewritten: %w.", err)
		}
		return a.done(jsonOut, "", "Approve for me is off: every job waits for your yes.", "hexaship inbox")
	}
	// Stricter than other yeses, because it goes on for every job after: a person at a terminal, who types it. No words
	// passed on with --said are enough.
	if !a.agentInside() && !a.atTerminal() {
		return 1, errors.New("Approve for me can only be switched on at a terminal, by you: run `hexaship settings approve-for-me on` " +
			"there and type yes. --said is not enough.")
	}
	by, err := a.personOnly(said, "hexaship settings approve-for-me on") // refuses inside an agent
	if err != nil {
		return 1, err
	}
	fmt.Fprintf(a.Err, "%s\nType yes to switch it on: ", approveForMeMeans)
	typed, ok := a.readYes()
	if !ok {
		return 1, errors.New("Approve for me was not switched on.")
	}
	words := fmt.Sprintf("typed %q at the terminal", typed)
	if said = strings.TrimSpace(said); said != "" {
		words = fmt.Sprintf("said %q and %s", said, words)
	}
	now := time.Now().Truncate(time.Second) // the date as config.json keeps it, so the two are the same
	s := core.ApproveForMe{On: true, Said: words, Date: now.Format(time.RFC3339)}
	// Written to the decisions first: it counts only with this record.
	if err := a.recordSetting(ctx, core.RecordForMeOn, by, words, now); err != nil {
		return 1, fmt.Errorf("Approve for me was not switched on: the decision could not be written: %w", err)
	}
	if err := core.SaveApproveForMe(&s); err != nil {
		return 1, fmt.Errorf("Approve for me was not switched on: %w", err)
	}
	return a.done(jsonOut, "", "Approve for me is on. "+approveForMeMeans+" Jobs already waiting stay waiting. Switch it off with `hexaship settings approve-for-me off`.", "hexaship status")
}

func (a *App) recordSetting(ctx context.Context, action, by, why string, at time.Time) error {
	s, ok := a.Eng.Store.(core.Recorder)
	if !ok {
		return errors.New("the decisions cannot be written")
	}
	return s.AddRecord(ctx, core.Record{Action: action, By: by, Why: why, At: at})
}

// soulsLine names the instructions each role works by: "planner Small and plain, builder Small diffs, reviewer Strict about tests".
func soulsLine(r core.Roles) string {
	line := "planner " + r.Planner.SoulOf("planner").Name + ", builder " + r.Builder.SoulOf("builder").Name
	if r.Reviewer.Tool != "none" {
		line += ", reviewer " + r.Reviewer.SoulOf("reviewer").Name
	}
	return line
}

// rolesNow is who does what as a job started now would have it. When nobody chose, that depends on the tools that are ready,
// so they are asked, as the engine asks them.
func (a *App) rolesNow(ctx context.Context, s core.Settings) (core.Roles, bool) {
	if r, saved := s.RolesFrom(); saved {
		return r, true
	}
	return s.RolesFor(a.Eng.Agents.Available(ctx))
}

// rolesSetting shows who plans, builds and reviews, and at a terminal lets the person choose each with the arrow keys.
func (a *App) rolesSetting(ctx context.Context, jsonOut bool) (int, error) {
	if len(a.pos) > 0 {
		return 2, usageError("Write: hexaship settings roles. It asks at a terminal; the dashboard's Settings page changes them too.")
	}
	cur, saved := a.rolesNow(ctx, core.ReadSettings())
	if jsonOut || !a.atTerminal() {
		if jsonOut {
			a.printJSON(map[string]any{"roles": cur, "saved": saved, "says": rolesLine(cur)})
			return 0, nil
		}
		fmt.Fprintln(a.Out, rolesLine(cur)+".")
		fmt.Fprintln(a.Out, "To change it, run `hexaship settings roles` at a terminal, or use the dashboard's Settings page.")
		return 0, nil
	}
	fmt.Fprintln(a.Out, "Now: "+rolesLine(cur)+".")
	r, err := a.chooseRoles(ctx, cur)
	if err != nil {
		return 1, errors.New("Nothing was changed.")
	}
	if r.Equal(cur) && saved {
		return a.done(jsonOut, "", "Nothing changed: "+rolesLine(r)+".", "hexaship status")
	}
	if err := core.SaveRoles(r); err != nil {
		return 1, fmt.Errorf("Not saved: %v.", err)
	}
	msg := "Saved: " + rolesLine(r) + ". Instructions: " + soulsLine(r) + ". " + rolesApply
	if !r.Reviewer.Same(r.Builder) && r.Reviewer.Tool != "none" {
		return a.done(jsonOut, "", msg, "hexaship status")
	}
	return a.done(jsonOut, "", msg+" Approve for me never merges a job the builder reviewed itself.", "hexaship status")
}
