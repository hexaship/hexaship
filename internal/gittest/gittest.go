// Package gittest keeps tests away from the repository they are run from.
//
// git exports GIT_DIR and friends to hooks and to `git rebase -x`. A test run
// from there inherits them, so every git call a fixture makes, directly or
// through the code under test, acts on that repository instead of its own.
// Isolate clears them for the whole process.
package gittest

import (
	"os"
	"strings"
)

// DevNull is where GIT_CONFIG_GLOBAL points so the user's own git config is
// never read.
const DevNull = "/dev/null"

// repoVars is `git rev-parse --local-env-vars`: every variable that tells git
// which repository, work tree, index or object store to use.
var repoVars = []string{
	"GIT_ALTERNATE_OBJECT_DIRECTORIES",
	"GIT_CONFIG",
	"GIT_CONFIG_PARAMETERS",
	"GIT_CONFIG_COUNT",
	"GIT_OBJECT_DIRECTORY",
	"GIT_DIR",
	"GIT_WORK_TREE",
	"GIT_IMPLICIT_WORK_TREE",
	"GIT_GRAFT_FILE",
	"GIT_INDEX_FILE",
	"GIT_NO_REPLACE_OBJECTS",
	"GIT_REPLACE_REF_BASE",
	"GIT_PREFIX",
	"GIT_SHALLOW_FILE",
	"GIT_COMMON_DIR",
	// Not in rev-parse's list, but they change where git reads and writes.
	"GIT_NAMESPACE",
	"GIT_QUARANTINE_PATH",
	"GIT_TEMPLATE_DIR",
}

// repoVarPrefixes are the numbered GIT_CONFIG_COUNT entries.
var repoVarPrefixes = []string{"GIT_CONFIG_KEY_", "GIT_CONFIG_VALUE_"}

// Isolate removes every repository-locating git variable from the process
// environment and points GIT_CONFIG_GLOBAL at /dev/null. Call it from an init
// in each test package (gitenv_test.go), so it runs before any test and before
// any TestMain.
//
// A test file must not run git from a package-level variable or from its own
// init(): Go runs every package-level initialiser before any init(), and runs
// init()s in file-name order, so that git would run before Isolate. Run git
// from a test, a TestMain or a helper they call.
//
// GIT_CONFIG_NOSYSTEM is left alone: the system config belongs to the machine,
// not the user, and may carry what git needs to run there at all (for example
// safe.directory in a CI container). Tests that must not see it set
// GIT_CONFIG_SYSTEM themselves.
func Isolate() {
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); isRepoVar(name) {
			os.Unsetenv(name)
		}
	}
	os.Setenv("GIT_CONFIG_GLOBAL", DevNull)
}

// Env returns the current environment with the repository-locating variables
// removed, GIT_CONFIG_GLOBAL set to /dev/null, and extra (KEY=value) appended,
// for an exec.Cmd.Env that must not depend on Isolate having run.
func Env(extra ...string) []string {
	var env []string
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); !isRepoVar(name) && name != "GIT_CONFIG_GLOBAL" {
			env = append(env, kv)
		}
	}
	env = append(env, "GIT_CONFIG_GLOBAL="+DevNull)
	return append(env, extra...)
}

func isRepoVar(name string) bool {
	for _, v := range repoVars {
		if name == v {
			return true
		}
	}
	for _, p := range repoVarPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}
