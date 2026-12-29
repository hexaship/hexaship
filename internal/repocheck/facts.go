package repocheck

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
)

func reviewFinding(ctx context.Context, gh GitHub, remote, base string) Finding {
	f := Finding{ID: IDReview, Why: "Without it a change reaches " + base + " with nobody but its author having looked.",
		Evidence: []string{"https://github.com/" + remote + "/settings/rules"}}
	switch required, known := gh.ReviewRequired(ctx, remote, base); {
	case required:
		f.Status, f.Fact, f.Why = OK, base+" needs a review before a merge", ""
	case known:
		f.Status, f.Fact, f.Admin = Warn, base+" merges without a review", true
		f.Fix = "A repo admin adds a rule: Settings > Rules > Rulesets, for " + base + ", require a pull request with 1 approval."
	default:
		f.Status, f.Fact = Unknown, "could not tell whether "+base+" needs a review (GitHub shows branch protection to admins only)"
		f.Fix = "Ask a repo admin to look at Settings > Rules for " + base + "."
	}
	return f
}

// readFile reads one plain file of the export; what is not there or too big is empty.
func readFile(files fs.FS, name string) string {
	fi, err := fs.Stat(files, name)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 4<<20 {
		return ""
	}
	b, err := fs.ReadFile(files, name)
	if err != nil {
		return ""
	}
	return string(b)
}

// repoFiles lists the files up to three folders deep, leaving out what other people wrote and test data.
func repoFiles(files fs.FS) []string {
	var out []string
	fs.WalkDir(files, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			switch d.Name() {
			case "node_modules", "vendor", "testdata", "examples", "fixtures", "third_party":
				return fs.SkipDir
			}
			if strings.Count(p, "/") >= 3 {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() && len(out) < 20000 {
			out = append(out, p)
		}
		return nil
	})
	return out
}

type packageJSON struct {
	Dependencies    map[string]any `json:"dependencies"`
	DevDependencies map[string]any `json:"devDependencies"`
}

var (
	goRequire = regexp.MustCompile(`(?m)^require\b`)
	// name -> the lockfiles that pin it; any one of them, beside it or in a folder above, counts.
	lockfiles = map[string][]string{
		"go.mod":         {"go.sum"},
		"package.json":   {"package-lock.json", "npm-shrinkwrap.json", "pnpm-lock.yaml", "yarn.lock", "bun.lockb", "bun.lock"},
		"pyproject.toml": {"poetry.lock", "uv.lock", "pdm.lock", "Pipfile.lock"},
		"Pipfile":        {"Pipfile.lock"},
		"Cargo.toml":     {"Cargo.lock"},
		"Gemfile":        {"Gemfile.lock"},
		"composer.json":  {"composer.lock"},
	}
)

// lockfileFinding says whether every package manifest has its lockfile committed: the export holds committed files only.
func lockfileFinding(files fs.FS) Finding {
	f := Finding{ID: IDLockfile, Status: OK, Why: "Without a lockfile a check can use other package versions than the ones you run."}
	var missing, unread, kept []string
	for _, p := range repoFiles(files) {
		locks, ok := lockfiles[path.Base(p)]
		if !ok {
			continue
		}
		switch path.Base(p) {
		case "go.mod":
			if !goRequire.MatchString(readFile(files, p)) {
				continue // nothing to pin
			}
		case "package.json":
			var pj packageJSON
			if json.Unmarshal([]byte(readFile(files, p)), &pj) != nil {
				unread = append(unread, p)
				continue
			}
			if len(pj.Dependencies)+len(pj.DevDependencies) == 0 {
				continue
			}
		}
		found := ""
		for dir := path.Dir(p); found == ""; dir = path.Dir(dir) {
			for _, l := range locks {
				if _, err := fs.Stat(files, path.Join(dir, l)); err == nil {
					found = path.Join(dir, l)
					break
				}
			}
			if dir == "." {
				break
			}
		}
		if found == "" {
			missing = append(missing, p)
		} else {
			kept = append(kept, found)
		}
	}
	switch {
	case len(missing) > 0:
		f.Status, f.Fact = Warn, "no lockfile is committed for "+few(missing)
		f.Fix = "Make the lockfile with your package manager and commit it."
		f.Evidence = missing
	case len(unread) > 0:
		f.Status, f.Fact = Unknown, "could not read "+few(unread)
		f.Fix = "Check the file is valid, then run this again."
		f.Evidence = unread
	case len(kept) > 0:
		slices.Sort(kept)
		kept = slices.Compact(kept)
		f.Fact, f.Why, f.Evidence = "committed: "+few(kept), "", kept
	default:
		f.Fact, f.Why = "no packages to pin", ""
	}
	return f
}

func few(list []string) string {
	if len(list) > 3 {
		return strings.Join(list[:3], ", ") + fmt.Sprintf(" and %d more", len(list)-3)
	}
	return strings.Join(list, ", ")
}

var (
	webDeps     = []string{"next", "nuxt", "vite", "react-scripts", "react-dom", "vue", "svelte", "@angular/core", "@sveltejs/kit", "astro", "@remix-run/react"}
	browserDeps = []string{"@playwright/test", "playwright", "cypress", "puppeteer", "selenium-webdriver", "webdriverio", "@wdio/cli"}
	webText     = map[string]*regexp.Regexp{
		"requirements.txt": regexp.MustCompile(`(?im)^\s*(django|flask)\b`),
		"pyproject.toml":   regexp.MustCompile(`(?i)["'\n](django|flask)\b`),
		"Gemfile":          regexp.MustCompile(`(?m)^\s*gem ['"]rails['"]`),
	}
	browserText = map[string]*regexp.Regexp{
		"requirements.txt": regexp.MustCompile(`(?im)^\s*(pytest-playwright|playwright|selenium)\b`),
		"pyproject.toml":   regexp.MustCompile(`(?i)["'\n](pytest-playwright|playwright|selenium)\b`),
		"Gemfile":          regexp.MustCompile(`(?m)^\s*gem ['"](capybara|selenium-webdriver)['"]`),
		"go.mod":           regexp.MustCompile(`chromedp|go-rod/rod|playwright-go`),
	}
	browserConfig = regexp.MustCompile(`^(playwright\.config|cypress\.config|wdio\.conf)\.[a-z]+$|^cypress\.json$`)
)

// browserFinding is for a web app that no browser check covers.
func browserFinding(files fs.FS, set inUse, base string) Finding {
	p := set.Profile
	var web, tested []string
	for _, name := range repoFiles(files) {
		file := path.Base(name)
		if browserConfig.MatchString(file) {
			tested = append(tested, name)
			continue
		}
		if file == "package.json" {
			var pj packageJSON
			if json.Unmarshal([]byte(readFile(files, name)), &pj) != nil {
				continue
			}
			has := func(dep string) bool {
				_, a := pj.Dependencies[dep]
				_, b := pj.DevDependencies[dep]
				return a || b
			}
			if slices.ContainsFunc(webDeps, has) {
				web = append(web, name)
			}
			if slices.ContainsFunc(browserDeps, has) {
				tested = append(tested, name)
			}
			continue
		}
		if re := webText[file]; re != nil && re.MatchString(readFile(files, name)) {
			web = append(web, name)
		}
		if re := browserText[file]; re != nil && re.MatchString(readFile(files, name)) {
			tested = append(tested, name)
		}
	}
	f := Finding{ID: IDBrowser, Status: OK, Why: "A page can break while every other test passes."}
	switch {
	case set.source == "unreadable" && len(web) > 0:
		f.Status, f.Fact = Unknown, "looks like a web app, but the check settings could not be read"
		f.Fix, f.Evidence = "Check "+set.name(base)+", then run this again.", web
	case p.Start == "" && len(web) == 0:
		f.Fact, f.Why = "no web app to open", ""
	case p.Start == "":
		f.Status, f.Fact = Warn, "looks like a web app, but no start command is set, so no change is opened in a browser"
		f.Fix = "Add \"start\" to " + set.name(base) + ": the command that serves the app on $PORT."
		f.Evidence = web
	case len(tested) == 0:
		f.Status, f.Fact = Warn, "a web app with no browser test of its own"
		f.Fix = "Add a browser test (for example Playwright) for the main page and run it on pull requests."
		f.Evidence = []string{set.path()}
	default:
		f.Fact, f.Why, f.Evidence = "browser tests: "+few(tested), "", tested
	}
	return f
}
