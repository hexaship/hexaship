package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// Settings is config.json in Home: one per machine, outside any repo, so a change cannot loosen it.
type Settings struct {
	Jobs struct {
		MaxRunning int `json:"max_running"`
	} `json:"jobs"`
	Box struct { // the agents' boxes; see Check for the check boxes'
		CPUs           int `json:"cpus"`
		MemoryMB       int `json:"memory_mb"`
		TimeoutMinutes int `json:"timeout_minutes"`
	} `json:"box"`
	Check struct { // the boxes that build and test a change
		MemoryMB int `json:"memory_mb"` // 0: worked out from the repository (package boxsize)
	} `json:"check"`
	Models struct {
		Claude string `json:"claude"`
		Codex  string `json:"codex"`
	} `json:"models"`
	Agents       AgentChoice  `json:"agents"` // the choice before roles; read only when there are no roles
	Roles        *Roles       `json:"roles"`
	ApproveForMe ApproveForMe `json:"approve_for_me"`
	Memory       Memory       `json:"memory"`
	Watch        Watch        `json:"watch"`
}

// Watch is the follow-up of a merge Hexaship made: for how long main's CI, deploys and health are watched, and each repo's
// health URL. It is in config.json, outside every repo, so no change and no repo can point the watch somewhere else.
type Watch struct {
	// Minutes is the window; nil is the default, and 0 switches the watch off. It is read with Settings.WatchMinutes.
	Minutes *int `json:"minutes,omitempty"`
	// Health is the URL to ask whether the app still answers, by "owner/repo". A repo with none is watched for CI and deploys only.
	Health map[string]string `json:"health,omitempty"`
}

// WatchMinutes is how long a merge is watched: 30 unless config.json says otherwise, 0 for not at all.
func (s Settings) WatchMinutes() int {
	if s.Watch.Minutes == nil {
		return limitWatch.Default
	}
	return *s.Watch.Minutes
}

// HealthURL is the health URL set for the repo ("owner/repo"), "" when there is none.
func (s Settings) HealthURL(remote string) string { return s.Watch.Health[remote] }

// MaxHealthURL is the longest health URL there can be.
const MaxHealthURL = 2000

// HealthShown is a health URL as it is written in the job's history, the inbox and the dashboard: without its query and
// fragment, where an address often keeps a secret. A person who set it has the whole of it in config.json.
func HealthShown(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	cut := u.RawQuery != "" || u.Fragment != ""
	u.RawQuery, u.Fragment, u.ForceQuery = "", "", false
	if cut {
		return u.String() + "?..."
	}
	return u.String()
}

// CheckHealthURL says what is wrong with a health URL, nil when it is fine: http or https, a host, no sign-in in the address.
func CheckHealthURL(raw string) error {
	if raw != strings.TrimSpace(raw) || raw == "" || len(raw) > MaxHealthURL || strings.ContainsFunc(raw, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return errors.New("the health URL must be one plain address of at most 2000 characters")
	}
	u, err := url.Parse(raw)
	switch {
	case err != nil || u.Host == "" || u.Hostname() == "":
		return errors.New("the health URL is not an address")
	case u.Scheme != "http" && u.Scheme != "https":
		return errors.New("the health URL must start with http:// or https://")
	case u.User != nil:
		return errors.New("the health URL must not hold a user name or password: Hexaship sends no credentials")
	}
	return nil
}

// AgentChoice is which coding tool runs jobs, chosen in `hexaship setup`. Empty means no choice: the builder is claude when it is
// ready, and the reviewer is the other tool if there is one.
type AgentChoice struct {
	Builder  string `json:"builder"`  // "claude" or "codex"
	Reviewer string `json:"reviewer"` // "claude", "codex", or "none" for a job with no second tool
}

// Check says what is wrong with the choice, nil when it is fine.
func (a AgentChoice) Check() error {
	tool := func(v string) bool { return v == "claude" || v == "codex" }
	switch {
	case a.Builder != "" && !tool(a.Builder):
		return fmt.Errorf("agents.builder is %q, it must be claude or codex", a.Builder)
	case a.Reviewer != "" && a.Reviewer != "none" && !tool(a.Reviewer):
		return fmt.Errorf("agents.reviewer is %q, it must be claude, codex or none", a.Reviewer)
	case a.Reviewer != "" && a.Reviewer == a.Builder:
		return fmt.Errorf("agents.reviewer and agents.builder are both %s, they must differ", a.Builder)
	}
	return nil
}

// ApproveForMe is the person's standing yes: a job with nothing left to look at merges without asking again. It is on only
// with the person's words and the date beside it, so a bare "on": true switches nothing on.
type ApproveForMe struct {
	On   bool   `json:"on"`
	Said string `json:"said"` // the person's words when they switched it on
	Date string `json:"date"` // when, RFC 3339
}

// Active says whether config.json holds the setting as switching it on writes it: the person's words and a date that has
// come. It is not enough to merge anything: see Recorded.
func (a ApproveForMe) Active() bool {
	at, err := time.Parse(time.RFC3339, a.Date)
	return a.On && strings.TrimSpace(a.Said) != "" && err == nil && !at.After(time.Now().Add(time.Minute))
}

// What the records call switching the setting.
const (
	RecordForMeOn  = "approve-for-me-on"
	RecordForMeOff = "approve-for-me-off"
)

// Recorded says whether the newest switch of the setting in the records (oldest first) switched this very one on: the same
// words at the same time. A config.json written by hand or by a script has no such record.
func (a ApproveForMe) Recorded(records []Record) bool {
	at, err := time.Parse(time.RFC3339, a.Date)
	if err != nil || !a.Active() {
		return false
	}
	for i := len(records) - 1; i >= 0; i-- {
		switch r := records[i]; r.Action {
		case RecordForMeOn:
			return r.Why == a.Said && r.At.Equal(at)
		case RecordForMeOff:
			return false
		}
	}
	return false
}

// SaveApproveForMe writes the setting, or removes it when a is nil, and keeps every other setting.
func SaveApproveForMe(a *ApproveForMe) error {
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
	default:
		if json.Unmarshal(b, &all) != nil {
			return fmt.Errorf("%s is not a JSON object; fix it", path)
		}
		if all == nil {
			all = map[string]json.RawMessage{}
		}
	}
	// JSON keys are read whatever their case, so every spelling goes.
	for k := range all {
		if strings.EqualFold(k, "approve_for_me") {
			delete(all, k)
		}
	}
	if a != nil {
		if all["approve_for_me"], err = json.Marshal(a); err != nil {
			return err
		}
	}
	if b, err = json.MarshalIndent(all, "", "  "); err != nil {
		return err
	}
	f, err := os.CreateTemp(Home(), "config-*.tmp") // readable by the person alone
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(append(b, '\n'))
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// MostRunning is the highest jobs.max_running there can be.
const MostRunning = 32

// Limit is one number in config.json: the value used when it is missing, and the range it must be in.
type Limit struct {
	Key     string `json:"key"`
	Default int    `json:"default"`
	Low     int    `json:"min"`
	High    int    `json:"max"`
}

var (
	limitJobs    = Limit{"jobs.max_running", 2, 1, MostRunning}
	limitCPUs    = Limit{"box.cpus", 2, 1, 64}
	limitMemory  = Limit{"box.memory_mb", 4096, 512, 262144}
	limitTimeout = Limit{"box.timeout_minutes", 15, 1, 240}
	// 0 is a value of its own: no watch after a merge. Missing means 30, which is why the setting is a pointer.
	limitWatch = Limit{"watch.minutes", 30, 0, 240}
	// Default 0: no number of the person's; 0 may be saved too, to go back to that.
	limitCheckMemory = Limit{"check.memory_mb", 0, 512, 262144}
)

// Limits lists every number config.json can hold. Reading and saving both go by it.
func Limits() []Limit {
	return []Limit{limitJobs, limitCPUs, limitMemory, limitTimeout, limitCheckMemory, limitWatch}
}

func (l Limit) check(v int) error {
	if v == 0 && l.Default == 0 {
		return nil
	}
	if v < l.Low || v > l.High {
		return fmt.Errorf("%s is %d, it must be from %d to %d", l.Key, v, l.Low, l.High)
	}
	return nil
}

// ReadSettings reads config.json. Whatever is missing, unreadable or out of range is the default.
func ReadSettings() Settings {
	s, _ := readSettings()
	return s
}

// CheckSettings says what is wrong with config.json, nil when nothing is or there is none.
func CheckSettings() error {
	_, err := readSettings()
	return err
}

func readSettings() (Settings, error) {
	var s Settings
	b, err := os.ReadFile(filepath.Join(Home(), "config.json"))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		err = nil
	case err == nil:
		// A syntax error leaves everything empty; a value of the wrong type leaves only that one empty.
		err = json.Unmarshal(b, &s)
	}
	bound := func(l Limit, v *int) {
		bad := l.check(*v)
		if bad == nil {
			return
		}
		if *v != 0 && err == nil {
			err = bad
		}
		*v = l.Default
	}
	bound(limitJobs, &s.Jobs.MaxRunning)
	bound(limitCPUs, &s.Box.CPUs)
	bound(limitMemory, &s.Box.MemoryMB)
	bound(limitTimeout, &s.Box.TimeoutMinutes)
	bound(limitCheckMemory, &s.Check.MemoryMB)
	if m := s.Watch.Minutes; m != nil {
		if bad := limitWatch.check(*m); bad != nil {
			if err == nil {
				err = bad
			}
			s.Watch.Minutes = nil
		}
	}
	for repo, u := range s.Watch.Health {
		bad := CheckHealthURL(u)
		if !GoodRepoName(repo) {
			bad = fmt.Errorf("watch.health has %q, which is not owner/repo", repo)
		}
		if bad != nil {
			if err == nil {
				err = fmt.Errorf("watch.health.%s: %w", repo, bad)
			}
			delete(s.Watch.Health, repo)
		}
	}
	if bad := s.Agents.Check(); bad != nil {
		if err == nil {
			err = bad
		}
		s.Agents = AgentChoice{}
	}
	if s.Roles != nil {
		if bad := s.Roles.dropBadSouls(); bad != nil { // a bad soul costs only itself: tools, models and the other souls stay
			if err == nil {
				err = bad
			}
		}
		if bad := s.Roles.Check(); bad != nil {
			if err == nil {
				err = bad
			}
			s.Roles = nil
		}
	}
	// Empty memory settings mean on, so a file or a section that cannot be read must say off instead: the person may have
	// switched it off there.
	if err != nil && !memoryReadable(b) {
		s.Memory = Memory{Off: true}
	}
	if bad := s.Memory.check(); bad != nil {
		if err == nil {
			err = bad
		}
		s.Memory = Memory{Off: true} // a section that cannot be read keeps nothing rather than guessing
	}
	if a := s.ApproveForMe; a.On && !a.Active() && err == nil {
		err = errors.New("approve_for_me has no words of yours with a date that has come, so it is off; switch it on with `hexaship settings approve-for-me on`")
	}
	return s, err
}

// memoryReadable says config.json parses and its memory section, if any, has the right types.
func memoryReadable(b []byte) bool {
	var all struct {
		Memory json.RawMessage `json:"memory"`
	}
	var m Memory
	return json.Unmarshal(b, &all) == nil && (all.Memory == nil || json.Unmarshal(all.Memory, &m) == nil)
}

var modelName = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9._:/\[\]-]{0,99})?$`)

// LockSettings waits for the one right to change config.json, across processes, and returns how to give it back. Every
// writer holds it from reading the file to replacing it, so that no change is lost, and for nothing longer.
func LockSettings() (release func(), err error) {
	if err := os.MkdirAll(Home(), 0o700); err != nil {
		return nil, errors.New("could not create the Hexaship folder")
	}
	f, err := os.OpenFile(filepath.Join(Home(), "config.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, errors.New("could not lock the settings")
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, errors.New("could not lock the settings")
	}
	return func() { f.Close() }, nil
}

// SaveSettings changes the given keys of config.json and keeps every other one. Numbers go by Limits; models are keyed
// "claude" and "codex", and an empty name means the tool's own. Nothing is written unless every value is good.
func SaveSettings(numbers map[string]int, models map[string]string) error {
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
	sections := map[string]map[string]json.RawMessage{}
	set := func(section, key string, v any) error {
		s := sections[section]
		if s == nil {
			s = map[string]json.RawMessage{}
			if raw, ok := all[section]; ok && (json.Unmarshal(raw, &s) != nil || s == nil) {
				return fmt.Errorf("%q in %s is not a JSON object; fix it first", section, path)
			}
			sections[section] = s
		}
		s[key], _ = json.Marshal(v)
		return nil
	}
	left := len(numbers)
	for _, l := range Limits() {
		v, ok := numbers[l.Key]
		if !ok {
			continue
		}
		left--
		if err := l.check(v); err != nil {
			return err
		}
		section, key, _ := strings.Cut(l.Key, ".")
		if err := set(section, key, v); err != nil {
			return err
		}
	}
	if left != 0 {
		return errors.New("that is not a setting")
	}
	for tool, name := range models {
		if tool != "claude" && tool != "codex" {
			return errors.New("that is not a setting")
		}
		if !modelName.MatchString(name) {
			return fmt.Errorf("models.%s is not a model name: use letters, numbers and . _ : / [ ] -", tool)
		}
		if err := set("models", tool, name); err != nil {
			return err
		}
	}
	for section, s := range sections {
		all[section], _ = json.Marshal(s)
	}
	out, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return errors.New("could not write the settings")
	}
	tmp, err := os.CreateTemp(Home(), "config.json.*") // CreateTemp makes it readable by this user alone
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

// SaveAgents writes which tool builds and which reviews, and keeps every other setting. Nothing is written unless the pair is
// good.
func SaveAgents(a AgentChoice) error {
	if a.Builder == "" {
		return errors.New("agents.builder is empty, it must be claude or codex")
	}
	if err := a.Check(); err != nil {
		return err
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
	if all["agents"], err = json.Marshal(a); err != nil {
		return errors.New("could not write the settings")
	}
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

// SaveHealthURL sets the health URL of one repo ("owner/repo"), or takes it away when u is empty, and keeps every other
// setting. Nothing is written unless it is good.
func SaveHealthURL(remote, u string) error {
	if !GoodRepoName(remote) {
		return errors.New("name the repo as owner/repo")
	}
	if u != "" {
		if err := CheckHealthURL(u); err != nil {
			return err
		}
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
	section := map[string]json.RawMessage{}
	if raw, ok := all["watch"]; ok && (json.Unmarshal(raw, &section) != nil || section == nil) {
		return fmt.Errorf(`"watch" in %s is not a JSON object; fix it first`, path)
	}
	health := map[string]string{}
	if raw, ok := section["health"]; ok && (json.Unmarshal(raw, &health) != nil || health == nil) {
		return fmt.Errorf(`"watch.health" in %s is not a JSON object of addresses; fix it first`, path)
	}
	if u == "" {
		delete(health, remote)
	} else {
		health[remote] = u
	}
	if len(health) == 0 {
		delete(section, "health")
	} else if section["health"], err = json.Marshal(health); err != nil {
		return errors.New("could not write the settings")
	}
	if all["watch"], err = json.Marshal(section); err != nil {
		return errors.New("could not write the settings")
	}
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
