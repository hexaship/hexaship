package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Memory is where the notes Hexaship keeps for each project live, and whether they are kept at all. It is in config.json,
// outside every repo, so no change and no repo's notes can switch it. Empty means on, kept in Home.
type Memory struct {
	Off   bool                  `json:"off,omitempty"`   // true: no notes are read or written, unless a repo says on
	Where string                `json:"where,omitempty"` // "home" (the default) or "repo"
	Repos map[string]MemoryRepo `json:"repos,omitempty"` // by "owner/repo": overrides the two above
}

// MemoryRepo is one repo's own choice. A nil field keeps the global one.
type MemoryRepo struct {
	On    *bool  `json:"on,omitempty"`
	Where string `json:"where,omitempty"`
}

// Where the notes are kept.
const (
	MemoryHome   = "home"
	MemoryInRepo = "repo"
)

var repoName = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// GoodRepoName says whether s is "owner/repo" with nothing that could leave a folder.
func GoodRepoName(s string) bool {
	if !repoName.MatchString(s) {
		return false
	}
	for _, p := range strings.Split(s, "/") {
		if p == "." || p == ".." {
			return false
		}
	}
	return true
}

func goodWhere(w string) bool { return w == "" || w == MemoryHome || w == MemoryInRepo }

func (m Memory) check() error {
	if !goodWhere(m.Where) {
		return fmt.Errorf("memory.where is %q, it must be home or repo", m.Where)
	}
	for name, r := range m.Repos {
		if !GoodRepoName(name) {
			return fmt.Errorf("memory.repos has %q, which is not owner/repo", name)
		}
		if !goodWhere(r.Where) {
			return fmt.Errorf("memory.repos.%s.where is %q, it must be home or repo", name, r.Where)
		}
	}
	return nil
}

// For says whether notes are kept for the repo ("owner/repo") and where.
func (m Memory) For(remote string) (on bool, where string) {
	on, where = !m.Off, m.Where
	if r, ok := m.Repos[remote]; ok {
		if r.On != nil {
			on = *r.On
		}
		if r.Where != "" {
			where = r.Where
		}
	}
	if where == "" {
		where = MemoryHome
	}
	return on, where
}

// SaveMemory changes the memory setting, for every repo when remote is "" or for that one, and keeps every other setting.
// A nil on or an empty where leaves that part as it is.
func SaveMemory(remote string, on *bool, where string) error {
	if remote != "" && !GoodRepoName(remote) {
		return errors.New("the repo must be written owner/repo")
	}
	if !goodWhere(where) {
		return errors.New("where must be home or repo")
	}
	release, err := LockSettings()
	if err != nil {
		return err
	}
	defer release()
	path := filepath.Join(Home(), "config.json")
	all := map[string]json.RawMessage{}
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return fmt.Errorf("could not read %s", path)
	case json.Unmarshal(b, &all) != nil || all == nil:
		return fmt.Errorf("%s is not a JSON object; fix it first, so nothing in it is lost", path)
	}
	var m Memory
	if raw, ok := all["memory"]; ok {
		if json.Unmarshal(raw, &m) != nil {
			return fmt.Errorf("\"memory\" in %s is not readable; fix it first", path)
		}
	}
	if remote == "" {
		if on != nil {
			m.Off = !*on
		}
		if where != "" {
			m.Where = where
		}
	} else {
		if m.Repos == nil {
			m.Repos = map[string]MemoryRepo{}
		}
		r := m.Repos[remote]
		if on != nil {
			v := *on
			r.On = &v
		}
		if where != "" {
			r.Where = where
		}
		m.Repos[remote] = r
	}
	if err := m.check(); err != nil {
		return err
	}
	for k := range all {
		if strings.EqualFold(k, "memory") {
			delete(all, k)
		}
	}
	all["memory"], _ = json.Marshal(m)
	out, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return errors.New("could not write the settings")
	}
	tmp, err := os.CreateTemp(Home(), "config.json.*")
	if err != nil {
		return errors.New("could not write the settings")
	}
	defer os.Remove(tmp.Name())
	_, werr := tmp.Write(append(out, '\n'))
	if cerr := tmp.Close(); werr != nil || cerr != nil || os.Rename(tmp.Name(), path) != nil {
		return errors.New("could not write the settings")
	}
	return nil
}
