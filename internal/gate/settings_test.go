package gate

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/work"
)

// The reviewer is told Hexaship added the file only while the version under review holds exactly what Hexaship wrote.
func TestTheReviewerIsToldOfTheSettingsOnlyWhenTheyAreOurs(t *testing.T) {
	ours := []byte(`{"test":"make test"}`)
	for name, c := range map[string]struct {
		inCopy string
		told   bool
	}{"ours": {string(ours), true}, "another": {`{"test":"true"}`, false}, "none": {"", false}} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, "new line")
			if c.inCopy != "" {
				write(t, filepath.Join(f.dir, core.ProfileFile), c.inCopy)
				if _, err := work.CommitAll(context.Background(), f.dir, "settings"); err != nil {
					t.Fatal(err)
				}
			}
			clean, err := work.Checkout(context.Background(), f.dir)
			if err != nil {
				t.Fatal(err)
			}
			job := *f.job
			job.WorkDir = clean
			res, err := f.gate().Run(context.Background(), core.GateRequest{Job: &job, WorkDir: f.dir, Intent: "change it",
				CheckCmd: f.checks + "/check.sh", Settings: ours}, nil)
			if err != nil || !res.Passed {
				t.Fatal(res.Reason, err)
			}
			if told := strings.Contains(f.prompt, "Hexaship itself added"); told != c.told {
				t.Fatal(told, f.prompt)
			}
		})
	}
}
