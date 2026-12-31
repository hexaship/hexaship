package repocheck

// The test drive in real boxes: build, tests and a start of the app, as a job's change is checked. The export and the job
// slots are fakes; the check is not.

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hexaship/hexaship/internal/box/boxtest"
	"github.com/hexaship/hexaship/internal/check"
	"github.com/hexaship/hexaship/internal/core"
)

type driveFiles map[string]string

func (f driveFiles) Export(_ context.Context, _, _, dir string) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	for name, body := range f {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			return "", err
		}
	}
	return "abc123", nil
}

type freeJobs struct{}

func (freeJobs) Halted(context.Context) (bool, error)      { return false, nil }
func (freeJobs) Slot(context.Context, int) (func(), error) { return func() {}, nil }

func TestDriveInARealBox(t *testing.T) {
	if err := check.Doctor(); err != nil {
		boxtest.Skip(t, "no box: ", err)
	}
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	drive := func(profile string) *Drive {
		c := Checker{Source: driveFiles{core.ProfileFile: profile, "index.html": "<p>hello</p>\n",
			"serve.js": "require('http').createServer((q, s) => s.end('<p>hello</p>')).listen(process.env.PORT)\n"},
			Drive: DriveInBox("/bin/false"), Jobs: freeJobs{}}
		d, err := c.TestDrive(context.Background(), "/repo", "acme/app", "main")
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	status := func(d *Drive) string {
		var s []string
		for _, x := range d.Steps {
			s = append(s, x.Status)
		}
		return strings.Join(s, " ")
	}

	d := drive(`{"build":"cp index.html serve.js {out}/","test":"echo '3 passing'","start":"node serve.js"}`)
	if !d.Passed || status(d) != "passed passed passed" {
		t.Fatalf("%+v", d)
	}

	d = drive(`{"test":"echo '1 failing'; exit 1","start":"echo cannot-listen; exit 1"}`)
	if d.Passed || d.Steps[1].Status != DriveFailed || d.Steps[2].Status == DrivePassed || d.Steps[2].Why == "" {
		t.Fatalf("%+v", d)
	}
	log, err := os.ReadFile(d.Steps[1].Output)
	if err != nil || !strings.Contains(string(log), "1 failing") {
		t.Fatalf("%v %q", err, log)
	}
}

// The drive's boxes are told which repo they are for, so they get the hosts allowed for it. No box is made here.
func TestDriveGivesTheBoxesTheRepo(t *testing.T) {
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	got := ""
	c := Checker{Source: driveFiles{core.ProfileFile: `{"test":"true"}`}, Jobs: freeJobs{},
		Drive: func(_ context.Context, _, _, _ string, p core.Profile) TestRun {
			got = p.Repo
			return TestRun{Build: "none", Tests: "passed"}
		}}
	if _, err := c.TestDrive(context.Background(), "/repo", "acme/app", "main"); err != nil || got != "acme/app" {
		t.Fatalf("%q %v", got, err)
	}
}

// A drive of settings with a migrate command never reads as a pass: migrations are not run here, and the line says so. Settings
// with nothing but migrate show that line and not the check's own wording. No box is made.
func TestDriveSaysItDoesNotRunMigrations(t *testing.T) {
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	const line = "Database migrations: the test drive does not run them; each change's check does."
	ran := 0
	drive := func(profile string) *Drive {
		c := Checker{Source: driveFiles{core.ProfileFile: profile}, Jobs: freeJobs{},
			Drive: func(_ context.Context, _, _, _ string, p core.Profile) TestRun {
				ran++
				return TestRun{Build: "none", Tests: "passed", Log: "3 passing"}
			}}
		d, err := c.TestDrive(context.Background(), "/repo", "acme/app", "main")
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	d := drive(`{"test":"echo '3 passing'","migrate":"m"}`)
	if d.Passed || !slices.Contains(d.NotChecked, line) || d.Steps[1].Status != DrivePassed {
		t.Fatalf("%+v", d)
	}
	if d = drive(`{"test":"echo '3 passing'"}`); !d.Passed || slices.Contains(d.NotChecked, line) {
		t.Fatalf("%+v", d)
	}
	before := ran
	d = drive(`{"migrate":"m"}`)
	if d.Passed || d.NotRun != line || strings.Contains(d.NotRun, "main branch") || ran != before {
		t.Fatalf("%+v (drove %d times)", d, ran-before)
	}
}
