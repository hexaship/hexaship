package gittest_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Every package with tests must call gittest.Isolate from an init in its own
// gitenv_test.go. Packages reach git in ways that are easy to miss (production
// code that shells out, a helper in another package), so the rule is for all
// of them: a new package cannot forget it.
func TestEveryTestPackageIsolatesGit(t *testing.T) {
	_, thisFile, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(thisFile), "..", "..")

	hasTests := map[string]bool{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "vendor", "testdata":
				return filepath.SkipDir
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
			t.Errorf("%s has tests but no gitenv_test.go; add it with: func init() { gittest.Isolate() }", rel)
		case !strings.Contains(string(b), "gittest.Isolate()"):
			t.Errorf("%s/gitenv_test.go does not call gittest.Isolate()", rel)
		}
	}
}
