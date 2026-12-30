package cli

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/memory"
)

// The notes in the dashboard. Reading them is a GET like the jobs; changing the setting or the text is a POST, with the token
// every change needs. Nothing here goes through an agent, and the text goes through the same key check as every other write.
const (
	memoryPath     = "/api/memory"
	memorySetPath  = "/api/memory/settings"
	memoryTextPath = "/api/memory/text"
)

// checkoutOf is a folder on this computer that holds remote: the dashboard's own folder, else the newest job's. "" when there
// is none, which leaves a repo kept "in the repo" without a project file to show.
func (d *dash) checkoutOf(ctx context.Context, remote string) string {
	if top, here, ok := originOf(ctx, d.app.Cwd); ok && here == remote {
		return top
	}
	jobs, err := d.app.Eng.Store.Jobs(ctx)
	if err != nil {
		return ""
	}
	dir := ""
	var newest *core.Job
	for _, j := range jobs {
		if j.Remote == remote && j.RepoDir != "" && (newest == nil || j.Created.After(newest.Created)) {
			newest, dir = j, j.RepoDir
		}
	}
	return dir
}

func (d *dash) notesPlace(ctx context.Context, remote string) memory.Place {
	return memory.Locate(core.ReadSettings().Memory, remote, d.checkoutOf(ctx, remote))
}

// repoParam is the repo a request names, "" for none; ok is false when it names one badly.
func repoParam(s string) (string, bool) {
	s = strings.TrimSpace(s)
	return s, s == "" || core.GoodRepoName(s)
}

// GET /api/memory?repo=owner/repo
func (d *dash) showMemory(w http.ResponseWriter, r *http.Request) {
	remote, ok := repoParam(r.URL.Query().Get("repo"))
	if !ok {
		fail(w, http.StatusBadRequest, "Name the repo as owner/repo.")
		return
	}
	p := d.notesPlace(r.Context(), remote)
	gOn, gWhere := core.ReadSettings().Memory.For("")
	out := map[string]any{"repo": remote, "on": p.On, "where": p.Where, "global": map[string]any{"on": gOn, "where": gWhere},
		"person": viewNotes(p, p.Person)}
	if remote != "" {
		project := viewNotes(p, p.Project)
		if p.Project == "" {
			project.Problem = "this repo's notes are kept in the repo, and no folder on this computer holds it yet"
		}
		out["project"] = project
	}
	reply(w, http.StatusOK, out)
}

// POST /api/memory/settings {repo?, on?, where?}; no repo changes it for every repo without a setting of its own.
func (d *dash) saveMemory(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Repo  string `json:"repo"`
		On    *bool  `json:"on"`
		Where string `json:"where"`
	}
	if !read(w, r, &in) {
		return
	}
	remote, ok := repoParam(in.Repo)
	if !ok || in.On == nil && in.Where == "" {
		fail(w, http.StatusBadRequest, "Send on, where or both, and the repo as owner/repo or none for every repo.")
		return
	}
	if err := core.SaveMemory(remote, in.On, in.Where); err != nil {
		fail(w, http.StatusBadRequest, "Not saved: "+err.Error()+".")
		return
	}
	reply(w, http.StatusOK, map[string]any{"message": "Saved. Jobs from now on use it."})
}

// POST /api/memory/text {repo: "owner/repo" | person: true, text}: replaces that notes file with the person's text.
func (d *dash) saveNotes(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Repo   string `json:"repo"`
		Person bool   `json:"person"`
		Text   string `json:"text"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2*memory.MostKept+bodyMax)) // the notes may be long, and JSON escapes them
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || dec.Decode(&struct{}{}) != io.EOF {
		fail(w, http.StatusBadRequest, "That could not be read. Are the notes very long?")
		return
	}
	remote, ok := repoParam(in.Repo)
	if !ok || in.Person == (remote != "") {
		fail(w, http.StatusBadRequest, "Send either the repo as owner/repo or person: true.")
		return
	}
	if strings.ContainsRune(in.Text, 0) {
		fail(w, http.StatusBadRequest, "That has a character notes cannot take.")
		return
	}
	p := d.notesPlace(r.Context(), remote)
	path := p.Person
	if !in.Person {
		if path = p.Project; path == "" {
			fail(w, http.StatusBadRequest, "This repo's notes are kept in the repo, and no folder on this computer holds it yet.")
			return
		}
	}
	if err := memory.Save(p, path, in.Text); err != nil {
		fail(w, http.StatusBadRequest, "Not saved: "+err.Error()+".")
		return
	}
	reply(w, http.StatusOK, map[string]any{"message": "Saved. The next job reads it.", "path": path})
}
