package incoming

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func diffOf(file, old, new string) string {
	var b strings.Builder
	b.WriteString("diff --git a/" + file + " b/" + file + "\n--- a/" + file + "\n+++ b/" + file + "\n@@ -1,3 +1,3 @@\n context\n")
	for _, l := range strings.Split(old, "\n") {
		if l != "" {
			b.WriteString("-" + l + "\n")
		}
	}
	for _, l := range strings.Split(new, "\n") {
		if l != "" {
			b.WriteString("+" + l + "\n")
		}
	}
	return b.String()
}

// Omvana, 28-12: Dependabot moved the images from Node 22 to 26; CI runs Node 24 and never builds the images, so the checks
// passed and the first build would have been the production deploy. The receipt says that nothing built it.
func TestRuntimeChangeIsNeverTakenAsBuilt(t *testing.T) {
	patch := diffOf("apps/web/Dockerfile", "FROM node:22-alpine AS build\nFROM node:22-alpine", "FROM node:26-alpine AS build\nFROM node:26-alpine") +
		diffOf(".nvmrc", "22", "26") +
		diffOf("package.json", `  "packageManager": "pnpm@9.1.0",`, `  "packageManager": "pnpm@10.2.0",`) +
		diffOf("go.mod", "go 1.24", "go 1.25") +
		diffOf("src/app.ts", "FROM node:1", "FROM node:2") // not a build file
	src := t.TempDir()
	got := runtimeLines([]byte(patch), nil, src, false)
	want := []string{
		"base image this change moves (apps/web/Dockerfile: node:22-alpine to node:26-alpine): Hexaship's box does not build that image, and Hexaship found no workflow step on this branch that builds an image, so the first build of it may be the deploy",
		"runtime version this change moves (.nvmrc: 22 to 26)",
		"(package.json: packageManager pnpm@9.1.0 to packageManager pnpm@10.2.0)",
		"(go.mod: go 1.24 to go 1.25)",
	}
	if len(got) != len(want) {
		t.Fatalf("%d lines, want %d: %q", len(got), len(want), got)
	}
	for i, w := range want {
		if !strings.HasPrefix(got[i], notTested) || !strings.Contains(got[i], w) {
			t.Errorf("line %d: %q does not say %q", i, got[i], w)
		}
	}
	// A workflow that builds images is named, never taken to have built this one.
	os.MkdirAll(filepath.Join(src, ".github", "workflows"), 0o700)
	os.WriteFile(filepath.Join(src, ".github", "workflows", "deploy.yml"), []byte("steps:\n  - uses: docker/build-push-action@v6\n"), 0o600)
	os.WriteFile(filepath.Join(src, ".github", "workflows", "ci.yml"), []byte("steps:\n  - run: pnpm test\n"), 0o600)
	got = runtimeLines([]byte(diffOf("Dockerfile", "FROM node:22", "FROM node:26")), nil, src, false)
	if len(got) != 1 || !strings.Contains(got[0], "a workflow seems to build images (deploy.yml); see that it built this one before you deploy") {
		t.Errorf("%q", got)
	}
}

func TestNoRuntimeLineWhenNothingMoves(t *testing.T) {
	for _, patch := range []string{
		diffOf("Dockerfile", "RUN npm ci", "RUN npm ci --omit=dev"),                                                                       // FROM unchanged
		diffOf("Dockerfile", "FROM node:22\nRUN a", "FROM node:22\nRUN b"),                                                                // FROM came back as it was
		diffOf("package.json", `  "version": "1.0.0",`, `  "version": "1.0.1",`),                                                          // not a runtime
		diffOf("go.mod", "require x v1", "require x v2"),                                                                                  // a dependency, not the toolchain
		diffOf(".nvmrc", "# comment", "# other comment"),                                                                                  // a comment
		"diff --git a/Dockerfile b/Dockerfile\ndeleted file mode 100644\n--- a/Dockerfile\n+++ /dev/null\n@@ -1 +0,0 @@\n-FROM node:22\n", // removed
	} {
		if got := runtimeLines([]byte(patch), nil, t.TempDir(), false); len(got) != 0 {
			t.Errorf("%q: %q", patch, got)
		}
	}
}

// When the patch was cut, a runtime file it does not show is named as unread, not passed over.
func TestRuntimeFileInACutPatchIsNamed(t *testing.T) {
	got := runtimeLines(nil, []string{"src/a.ts", "deploy/Dockerfile.api", ".node-version"}, t.TempDir(), true)
	if len(got) != 2 || !strings.Contains(got[0], "whether deploy/Dockerfile.api moves") || !strings.Contains(got[1], "whether .node-version moves") {
		t.Errorf("%q", got)
	}
	if got := runtimeLines(nil, []string{"deploy/Dockerfile.api"}, t.TempDir(), false); len(got) != 0 {
		t.Errorf("whole patch: %q", got)
	}
}

// From review: an ARG a FROM reads, Compose images, one-line engines and short digests count; a dependency named pnpm, a
// stage started from an earlier one, and scratch do not.
func TestRuntimeChangesReviewCases(t *testing.T) {
	src := t.TempDir()
	os.WriteFile(filepath.Join(src, "Dockerfile"), []byte("ARG NODE_VERSION=26\nFROM node:${NODE_VERSION} AS build\nFROM build AS test\nFROM scratch\n"), 0o600)
	patch := diffOf("Dockerfile", "ARG NODE_VERSION=22", "ARG NODE_VERSION=26\nFROM build AS test\nFROM scratch") +
		diffOf("docker-compose.yml", "    image: postgres:15", "    image: postgres:17") +
		diffOf("package.json", `  "engines": {"node": ">=22"},`+"\n"+`    "pnpm": "^9.0.0"`, `  "engines": {"node": ">=26"},`+"\n"+`    "pnpm": "^10.0.0"`) +
		diffOf("deploy/Dockerfile.api", "FROM node:22@sha256:"+strings.Repeat("a", 64), "FROM node:22@sha256:"+strings.Repeat("b", 64))
	got := runtimeChanges([]byte(patch), src)
	want := []runtimeChange{
		{"Dockerfile", "NODE_VERSION=22 to NODE_VERSION=26"},
		{"docker-compose.yml", "postgres:15 to postgres:17"},
		{"package.json", "node >=22 to node >=26"},
		{"deploy/Dockerfile.api", "node:22@sha256:aaaaaaaaaaaa… to node:22@sha256:bbbbbbbbbbbb…"},
	}
	if len(got) != len(want) {
		t.Fatalf("%q", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%d: %q, want %q", i, got[i], want[i])
		}
	}
	if l := runtimeLines([]byte(diffOf("compose.yaml", "image: redis:7", "image: redis:8")), nil, src, false); len(l) != 1 || !strings.Contains(l[0], "the base image this change moves") {
		t.Errorf("%q", l)
	}
}

// From review: an ARG no FROM reads is a release number, not a base image; a forged "+++" line inside a hunk stays content.
func TestRuntimeArgOnlyWhenAFromReadsIt(t *testing.T) {
	src := t.TempDir()
	os.WriteFile(filepath.Join(src, "Dockerfile"), []byte("ARG NODE_VERSION=26\nARG APP_VERSION=1.4.3\nFROM node:${NODE_VERSION}-alpine\n"), 0o600)
	got := runtimeChanges([]byte(diffOf("Dockerfile", "ARG APP_VERSION=1.4.2", "ARG APP_VERSION=1.4.3")), src)
	if len(got) != 0 {
		t.Errorf("%q", got)
	}
	forged := "diff --git a/Dockerfile b/Dockerfile\n--- a/Dockerfile\n+++ b/Dockerfile\n@@ -1,2 +1,3 @@\n+++ b/README.md\n-FROM node:22\n+FROM node:26\n"
	if got := runtimeChanges([]byte(forged), t.TempDir()); len(got) != 1 || got[0].file != "Dockerfile" {
		t.Errorf("forged: %q", got)
	}
}
