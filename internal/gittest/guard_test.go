package gittest_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// moduleRoot is the module's folder. go test runs in the package folder, so it
// is two levels up; this holds under -trimpath, unlike runtime.Caller.
func moduleRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(wd, "..", "..")
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("no go.mod two levels above %s", wd)
	}
	return root
}

var isolateInit = regexp.MustCompile(`(?m)^func init\(\) \{ gittest\.Isolate\(\) \}$`)

// Every package with tests must call gittest.Isolate from an init in its own
// gitenv_test.go. Packages reach git in ways that are easy to miss (production
// code that shells out, a helper in another package), so the rule is for all
// of them: a new package cannot forget it.
func TestEveryTestPackageIsolatesGit(t *testing.T) {
	root := moduleRoot(t)

	hasTests := map[string]bool{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p == root {
				return nil
			}
			n := d.Name()
			if strings.HasPrefix(n, ".") || strings.HasPrefix(n, "_") || n == "node_modules" || n == "vendor" || n == "testdata" {
				return filepath.SkipDir
			}
			if _, err := os.Stat(filepath.Join(p, "go.mod")); err == nil {
				return filepath.SkipDir // another module
			}
			return nil
		}
		if strings.HasSuffix(d.Name(), "_test.go") {
			hasTests[filepath.Dir(p)] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(hasTests) < 10 {
		t.Fatalf("found only %d test packages under %s; the scan is broken", len(hasTests), root)
	}
	for dir := range hasTests {
		rel, _ := filepath.Rel(root, dir)
		b, err := os.ReadFile(filepath.Join(dir, "gitenv_test.go"))
		switch {
		case err != nil:
			t.Errorf("%s has tests but no gitenv_test.go; add one with the line: func init() { gittest.Isolate() }\n(its own tests must not run git from a package-level variable or an init(): those run before Isolate)", rel)
		case !isolateInit.Match(b):
			t.Errorf("%s/gitenv_test.go must contain the line: func init() { gittest.Isolate() }", rel)
		}
	}
}
