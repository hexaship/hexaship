package cli

// What the page may change. A job is only ever changed by running the command the person would type, so there is one
// implementation of every rule. That command has no terminal: approving and lifting a stop need the person's own words.
// Approving, and allowing a host, run inside this process instead of as a child, so that they count as the person's own
// (core.ViaDashboard): nothing on a command line can claim that.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/hexaship/hexaship/internal/box"
	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/github"
	"github.com/hexaship/hexaship/internal/mcp"
	"github.com/hexaship/hexaship/internal/models"
)

// read takes the one JSON object of a request into v, refusing what it does not know.
func read(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, bodyMax))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil || dec.Decode(&struct{}{}) != io.EOF {
		fail(w, http.StatusBadRequest, "That could not be read. Is what you typed very long?")
		return false
	}
	return true
}

type typed struct {
	Text   string `json:"text"`   // the person's words
	Commit string `json:"commit"` // approve only: the version the page showed them
}

func words(w http.ResponseWriter, r *http.Request) (typed, bool) {
	var t typed
	if !read(w, r, &t) {
		return t, false
	}
	t.Text = strings.TrimSpace(t.Text)
	if strings.ContainsRune(t.Text, 0) {
		fail(w, http.StatusBadRequest, "That has a character a command cannot take.")
		return t, false
	}
	return t, true
}

var versionShape = regexp.MustCompile(`^[0-9a-zA-Z]{7,64}$`) // the engine matches it against the checked version

// act runs one job command. Free text is one argument that cannot be read as an option.
func (d *dash) act(w http.ResponseWriter, r *http.Request, id, action string) {
	switch action {
	case "approve", "answer", "retry", "reject", "stop", "resume", "dismiss", "allow-host", "remove-host":
	default:
		fail(w, http.StatusNotFound, "There is nothing to do there.")
		return
	}
	t, ok := words(w, r)
	if !ok {
		return
	}
	var args []string
	switch action {
	case "approve":
		// Both are needed: without them the command would say how, and the page must never fill either in.
		if !versionShape.MatchString(t.Commit) {
			fail(w, http.StatusBadRequest, "Approving needs the version you looked at. Reload the page.")
			return
		}
		if t.Text == "" {
			fail(w, http.StatusBadRequest, "Type your yes in your own words.")
			return
		}
		args = []string{"approve", id, t.Commit, "--said=" + t.Text}
	case "answer":
		if t.Text == "" {
			fail(w, http.StatusBadRequest, "Type your answer first.")
			return
		}
		args = []string{"answer", id, " " + t.Text} // the space keeps a leading "-" from being an option; the engine trims it
	case "retry":
		args = []string{"retry", id}
		if t.Text != "" {
			// The page is the person typing: their words are the note, and may change the checks.
			args = append(args, "--note="+t.Text, "--said="+t.Text)
		}
	case "reject":
		args = []string{"reject", id}
		if t.Text != "" {
			args = append(args, "--why="+t.Text)
		}
	case "stop", "resume", "dismiss":
		args = []string{action, id}
	case "allow-host", "remove-host": // the job says which repo; the words are the host
		if err := box.CheckHost(t.Text); err != nil {
			fail(w, http.StatusBadRequest, "Not done: "+err.Error()+".")
			return
		}
		args = []string{"allow-host", "--job=" + id, t.Text}
		if action == "remove-host" {
			args = append(args, "--remove")
		}
	}
	if action == "approve" || action == "allow-host" || action == "dismiss" { // these count only from the person at the page
		d.commandBy(d.ctx, w, d.pressed, args)
		return
	}
	d.command(w, args)
}

// pressed runs one command in this process, as the person at the page.
func (d *dash) pressed(ctx context.Context, args []string) (string, int, error) {
	ctx, cancel := context.WithTimeout(ctx, callLimit)
	defer cancel()
	var out bytes.Buffer
	a := *d.app
	a.Out, a.Err, a.In, a.pos, a.TTY, a.page = &out, io.Discard, strings.NewReader(""), nil, false, true
	code := a.Run(ctx, args)
	return out.String(), code, nil
}

// stopSaid is what is recorded when the person stops everything without typing anything: pressing the button is their say.
const stopSaid = "pressed Stop all in the dashboard"

func (d *dash) stopAll(w http.ResponseWriter, r *http.Request) {
	t, ok := words(w, r)
	if !ok {
		return
	}
	if t.Text == "" {
		t.Text = stopSaid
	}
	d.command(w, []string{"stop", "--all", "--said=" + t.Text})
}

func (d *dash) resumeAll(w http.ResponseWriter, r *http.Request) {
	t, ok := words(w, r)
	switch {
	case !ok:
	case t.Text == "":
		fail(w, http.StatusBadRequest, "Lifting the stop is your call: say it in your own words.")
	default:
		d.command(w, []string{"resume", "--said=" + t.Text})
	}
}

// command runs one command and passes on what it said.
func (d *dash) command(w http.ResponseWriter, args []string) { d.commandIn(d.ctx, w, args) }

func (d *dash) commandIn(ctx context.Context, w http.ResponseWriter, args []string) {
	d.commandBy(ctx, w, d.run, args)
}

func (d *dash) commandBy(ctx context.Context, w http.ResponseWriter, run mcp.Runner, args []string) {
	out, code, err := run(ctx, append(args, "--json"))
	var got struct {
		Message    string `json:"message"`
		Error      string `json:"error"`
		InstallURL string `json:"install_url"`
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) { // only the login has a time limit of its own
		fail(w, http.StatusGatewayTimeout, "GitHub did not answer in time. Try again.")
		return
	}
	if err != nil || json.Unmarshal([]byte(out), &got) != nil {
		fail(w, http.StatusBadGateway, "`hexaship "+args[0]+"` did not answer, so what it did is not known. Look before trying again.")
		return
	}
	if code != 0 {
		if got.Error == "" {
			got.Error = "`hexaship " + args[0] + "` did not work."
		}
		fail(w, http.StatusConflict, got.Error)
		return
	}
	reply(w, http.StatusOK, map[string]any{"message": got.Message, "install_url": got.InstallURL})
}

// offSaid is what is recorded when the person switches Approve for me off from the page.
const offSaid = "pressed Switch it off in the dashboard"

// approveForMeOff runs `settings approve-for-me off`. There is nothing here to switch it on with: that is done at a terminal.
func (d *dash) approveForMeOff(w http.ResponseWriter, r *http.Request) {
	if read(w, r, &struct{}{}) {
		d.command(w, []string{"settings", "approve-for-me", "off", "--said=" + offSaid})
	}
}

// forMeShown is Approve for me as the page shows it, by the same rule as the command: on only with its record.
func (d *dash) forMeShown(ctx context.Context) map[string]any {
	s, on := d.app.forMe(ctx)
	if on {
		return map[string]any{"on": true, "said": s.Said, "date": s.Date}
	}
	// unrecorded: config.json says on, and no record of the person switching it on matches it. The page offers off.
	return map[string]any{"on": false, "unrecorded": s.On}
}

func (d *dash) showSettings(w http.ResponseWriter, r *http.Request) {
	s := core.ReadSettings()
	path := filepath.Join(core.Home(), "config.json")
	// Which keys the file itself sets, so the page can say when a default is in use.
	var file map[string]map[string]any
	if b, err := os.ReadFile(path); err == nil {
		var all map[string]json.RawMessage
		if json.Unmarshal(b, &all) == nil {
			file = map[string]map[string]any{}
			for k, raw := range all {
				var m map[string]any
				if json.Unmarshal(raw, &m) == nil {
					file[k] = m
				}
			}
		}
	}
	set := []string{}
	for section, m := range file {
		for k := range m {
			set = append(set, section+"."+k)
		}
	}
	problem := ""
	if err := core.CheckSettings(); err != nil {
		problem = err.Error()
	}
	login, lerr := github.LoginChoice()
	gh := map[string]any{"login": login}
	if lerr != nil {
		gh["problem"] = lerr.Error()
	}
	if d.app.GitHubApp != nil {
		name, saved := d.app.GitHubApp()
		gh["app_name"], gh["app_saved"] = name, saved
	}
	shown := path
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(path, home+string(os.PathSeparator)) {
		shown = "~" + strings.TrimPrefix(path, home)
	}
	reply(w, http.StatusOK, map[string]any{"file": shown, "limits": core.Limits(), "set": set, "problem": problem, "github": gh,
		"approve_for_me": d.forMeShown(r.Context()),
		"numbers": map[string]int{"jobs.max_running": s.Jobs.MaxRunning, "box.cpus": s.Box.CPUs, "box.memory_mb": s.Box.MemoryMB,
			"box.timeout_minutes": s.Box.TimeoutMinutes, "check.memory_mb": s.Check.MemoryMB, "watch.minutes": s.WatchMinutes()},
		"health": s.Watch.Health,
		"models": map[string]string{"claude": s.Models.Claude, "codex": s.Models.Codex},
		"roles":  d.rolesShown(r.Context(), s)})
}

// rolesShown is who plans, builds and reviews, with what a picker offers for each, for the Settings page. The model lists are
// the kept ones: reading them live is POST /api/models, which the page asks for.
func (d *dash) rolesShown(ctx context.Context, s core.Settings) map[string]any {
	r, saved := d.app.rolesNow(ctx, s)
	claude, codex := models.Cached("claude"), models.Cached("codex")
	return map[string]any{"saved": saved, "planner": r.Planner, "builder": r.Builder, "reviewer": r.Reviewer,
		// What each role runs with now: its own soul, else the default. A role's own "soul" is there only when one was chosen,
		// so a page that posts the roles back unchanged does not fix today's default text into the settings.
		"souls_now": soulsNow(r),
		"says":      rolesLine(r),
		"tools":     map[string][]string{"planner": {"claude", "codex"}, "builder": {"claude", "codex"}, "reviewer": {"claude", "codex", "none"}},
		"models":    map[string][]core.Choice{"claude": claude.Choices, "codex": codex.Choices},
		"lists":     map[string]models.List{"claude": claude, "codex": codex},
		"souls": map[string][]core.Soul{"planner": core.PresetSouls("planner"), "builder": core.PresetSouls("builder"),
			"reviewer": core.PresetSouls("reviewer")},
		"soul_limits": map[string]int{"name": core.SoulNameMax, "text": core.SoulTextMax}}
}

// rolesApply says when a change to the roles counts: a job's tools are set when it starts, but each step reads the model
// and the instructions then.
const rolesApply = "New jobs use it, and so does a running job's next step for models and instructions; its tools stay."

// soulsNow is what each role works by now; no reviewer's when the builder reviews its own work.
func soulsNow(r core.Roles) map[string]core.Soul {
	out := map[string]core.Soul{"planner": r.Planner.SoulOf("planner"), "builder": r.Builder.SoulOf("builder")}
	if r.Reviewer.Tool != "none" {
		out["reviewer"] = r.Reviewer.SoulOf("reviewer")
	}
	return out
}

// listModels reads the model lists live, or again with {"refresh": true}, for the Settings page's pickers.
func (d *dash) listModels(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Refresh bool `json:"refresh"`
	}
	if !read(w, r, &in) {
		return
	}
	get := d.app.Models
	if get == nil {
		get = func(_ context.Context, tool string, _ bool) models.List { return models.Cached(tool) }
	}
	out := map[string]models.List{}
	for _, tool := range []string{"claude", "codex"} {
		out[tool] = get(r.Context(), tool, in.Refresh)
	}
	reply(w, http.StatusOK, map[string]any{"lists": out})
}

func (d *dash) saveSettings(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Numbers map[string]int    `json:"numbers"`
		Models  map[string]string `json:"models"`
		Roles   *core.Roles       `json:"roles"`
		// Health is each repo's health URL as the page now has it; an empty one takes the repo's away.
		Health map[string]string `json:"health"`
	}
	if !read(w, r, &in) {
		return
	}
	if in.Roles != nil {
		if err := in.Roles.Check(); err != nil {
			fail(w, http.StatusBadRequest, "Not saved: "+err.Error()+".")
			return
		}
	}
	for repo, u := range in.Health { // checked as a whole before anything is written
		if !core.GoodRepoName(repo) {
			fail(w, http.StatusBadRequest, "Not saved: "+repo+" is not owner/repo.")
			return
		}
		if u != "" {
			if err := core.CheckHealthURL(u); err != nil {
				fail(w, http.StatusBadRequest, "Not saved: "+repo+": "+err.Error()+".")
				return
			}
		}
	}
	if err := core.SaveSettings(in.Numbers, in.Models); err != nil {
		fail(w, http.StatusBadRequest, "Not saved: "+err.Error()+".")
		return
	}
	for repo, u := range in.Health {
		if err := core.SaveHealthURL(repo, u); err != nil {
			fail(w, http.StatusBadRequest, "Not saved: "+err.Error()+".")
			return
		}
	}
	if in.Roles != nil {
		if err := core.SaveRoles(*in.Roles); err != nil {
			fail(w, http.StatusBadRequest, "Not saved: "+err.Error()+".")
			return
		}
	}
	reply(w, http.StatusOK, map[string]any{"message": "Saved. " + rolesApply})
}

// login chooses the GitHub login by running `init --github X --login-only`, so the rules are the command's. The App is not
// created from the page: that is left to the command at a terminal, which walks the person through it.
func (d *dash) login(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Login string `json:"login"`
		Text  string `json:"text"`
	}
	if !read(w, r, &in) {
		return
	}
	a := d.app
	said := strings.TrimSpace(in.Text)
	switch {
	case in.Login != github.LoginOwn && in.Login != github.LoginApp:
		fail(w, http.StatusBadRequest, "The GitHub login is own or app.")
		return
	case said == "" || strings.ContainsRune(said, 0):
		fail(w, http.StatusBadRequest, "Changing the login is your call: say it in your own words.")
		return
	}
	saved := false
	if a.GitHubApp != nil {
		_, saved = a.GitHubApp()
	}
	if in.Login == github.LoginApp && !saved {
		fail(w, http.StatusConflict, "No Hexaship App is saved yet. Run `hexaship init --github app` in your repo.")
		return
	}
	if in.Login == github.LoginOwn { // your own login is checked against the repo the dashboard runs in
		if _, err := github.Origin(r.Context(), a.Cwd); err != nil {
			fail(w, http.StatusConflict, "Your own login is checked against your repo, and there is none here: start the dashboard from your repo.")
			return
		}
	}
	ctx, cancel := context.WithTimeout(d.ctx, time.Minute)
	defer cancel()
	d.commandIn(ctx, w, []string{"init", "--github", in.Login, "--login-only", "--said=" + said})
}
