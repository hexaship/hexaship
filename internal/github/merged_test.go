package github

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestMergedSince(t *testing.T) {
	d := t.TempDir()
	log := filepath.Join(d, "log")
	sha := strings.Repeat("a", 40)
	pr := func(n, updated, merged string) string {
		return `{"number":` + n + `,"title":"t","body":"b","base":"main","head":"fix","commit":"` + sha + `","url":"u","updated_at":"` + updated + `","merged_at":` + merged + `}`
	}
	list := []string{
		pr("5", "2026-03-01T00:00:00Z", `"2026-02-10T00:00:00Z"`),
		pr("4", "2026-02-20T00:00:00Z", "null"),                   // closed, not merged
		pr("3", "2026-02-15T00:00:00Z", `"2025-12-01T00:00:00Z"`), // merged before, touched since
		pr("2", "2026-01-01T00:00:00Z", `"2026-01-01T00:00:00Z"`),
		pr("1", "2025-12-30T00:00:00Z", `"2025-12-30T00:00:00Z"`),
	}
	script := "#!/bin/sh\necho \"$@\" >> " + log + "\ncase \"$*\" in\n*/commits*) printf '" + sha + "\\n" + sha + "\\n' ;;\n*/files*) printf 'new.go\\nold.go\\n' ;;\n*) cat <<'EOF'\n" + strings.Join(list, "\n") + "\nEOF\n;;\nesac\n"
	if err := os.WriteFile(filepath.Join(d, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", d+":"+os.Getenv("PATH"))
	got, err := New().MergedSince(context.Background(), "o/n", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Number != 5 || got[1].Number != 2 || got[0].Commit != sha || got[0].Base != "main" || got[0].Head != "fix" || got[0].Body != "b" {
		t.Fatalf("%+v", got)
	}
	files, err := New().PRFiles(context.Background(), "o/n", 5)
	if err != nil || !slices.Equal(files, []string{"new.go", "old.go"}) {
		t.Fatal(files, err)
	}
	if shas, err := New().PRCommits(context.Background(), "o/n", 5); err != nil || !slices.Equal(shas, []string{sha, sha}) {
		t.Fatal(shas, err)
	}
	// Only reads: no method but gh's default GET, and no field that would turn it into a POST.
	l := logText(log)
	for _, w := range []string{"--method", "-X ", " -f ", " -F ", "pr merge", "pr comment"} {
		if strings.Contains(l, w) {
			t.Errorf("%q in %s", w, l)
		}
	}
	if strings.Count(l, "&page=") != 1 {
		t.Error("read more pages than needed: " + l)
	}
}
