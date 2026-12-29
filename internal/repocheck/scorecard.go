package repocheck

// OpenSSF Scorecard (Apache-2.0, https://github.com/ossf/scorecard), its own release binary, pinned by sha256 and run on
// this computer, not in a box, with the person's whole gh sign-in. It is trusted there as gh and git are: the pin says
// which release runs, not what it does. Its answers become findings beside ours.

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/hexaship/hexaship/internal/core"
)

const (
	scorecardVersion = "5.7.0"
	scorecardBase    = "https://github.com/ossf/scorecard/releases/download/v" + scorecardVersion
	scorecardDocs    = "https://github.com/ossf/scorecard/blob/v" + scorecardVersion + "/docs/checks.md#"
	scorecardTime    = 3 * time.Minute // the download has this long, and so has a run

	maxTarball = 64 << 20
	maxBinary  = 128 << 20
	maxOutput  = 4 << 20
)

// ScorecardPin is the sha256 of one platform's release tarball (from scorecard_checksums.txt) and of the binary in it.
type ScorecardPin struct{ Tarball, Binary string }

var scorecardPins = map[string]ScorecardPin{
	"linux_amd64":  {"3b08ec0a8681806c3e744ec9210742a502c7d66f06f25523b70f7128738235d3", "9b2868dec1ca9f9c32fda97caeb7f3aba28bc74c1f982bd222f16749fe4b9211"},
	"linux_arm64":  {"4e1e472e629689aff5877ddf160e3df0d0bc9a94694342d91b17a5f3f83581e2", "69d55bb217095449f9de544ba40871cb145c68d0ead2ee36791f9c3b2e7c9ac0"},
	"darwin_amd64": {"d996794804b497d8bb267b8e7c6d5d91416437218cfbae97ecf85c7030c103dc", "2d1703748b8403470a97ff59f3eaefdea7bb6664fdf8920ec2ea97abeb5bbe73"},
	"darwin_arm64": {"5b9d68508787a16edadabc9559743d0ef8388b730dbccaaf3052788947050202", "db2928f13b02368c23bf534fce0e0ee4098dc262a4353aea0412aa58cf4e2d7e"},
}

// Scorecard says where the pinned binary comes from and is kept. The zero value is the real one; only tests set fields.
type Scorecard struct {
	BaseURL      string                  // the release's download folder
	Dir          string                  // where the binary is kept; "": tools/scorecard-<version> in Home
	GOOS, GOARCH string                  // "": this computer's
	Pins         map[string]ScorecardPin // by <os>_<arch>; nil: the release's
	Timeout      time.Duration           // 0: three minutes
}

// The checks asked for, in the order they are ranked.
var scorecardChecks = []struct{ name, id, why, fix string }{
	{"Dangerous-Workflow", IDScorecardWorkflow,
		"A workflow that runs untrusted text or code with rights on the repo lets a pull request change what reaches the main branch.",
		"Change the workflow lines named by Scorecard so that nothing from a pull request or issue runs with secrets or write access."},
	{"Token-Permissions", IDScorecardToken,
		"A workflow token that can write more than it needs lets one bad step change the repo.",
		"Give each workflow read-only `permissions:`, and add write access only to the job that needs it."},
	{"Branch-Protection", IDScorecardProtection,
		"Without protection a change can reach the main branch unreviewed or untested.",
		"A repo admin tightens the rule: Settings > Rules > Rulesets, for the main branch, require pull requests, approvals and status checks."},
	{"Code-Review", IDScorecardReview,
		"A change that nobody else looked at can carry a mistake no test catches.",
		"A repo admin requires an approval before a merge; the score rises as reviewed changes are merged."},
	{"CI-Tests", IDScorecardCITests,
		"A change merged without a test run is not proven.",
		"Run the tests on every pull request and make that check required; the score rises as tested changes are merged."},
	{"Pinned-Dependencies", IDScorecardPinned,
		"An action or dependency that is not pinned can change under you without a commit.",
		"Pin actions to a full commit hash, and dependencies by hash or lockfile, at the lines Scorecard names."},
	{"Binary-Artifacts", IDScorecardBinaries,
		"A committed binary cannot be reviewed.",
		"Remove the binary files from the repo and build them in CI instead."},
}

var (
	errScorecardHash = errors.New("its sha256 is not the pinned one, so it was not run")
	remoteName       = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
)

// The reasons Scorecard 5.7.0 gives, with a score of -1, for a check that had nothing to score
// (checks/evaluation/*.go). Any other -1 is a check it could not tell, and so is a reason it words differently.
const (
	nothingWorkflows  = "no workflows found"                   // Dangerous-Workflow
	nothingTokens     = "No tokens found"                      // Token-Permissions
	nothingDeps       = "no dependencies found"                // Pinned-Dependencies
	nothingPulls      = "no pull request found"                // CI-Tests
	nothingChangesets = "no changesets detected"               // Code-Review
	nothingPeople     = "Found no human activity in the last " // Code-Review; a count follows
)

func nothingToScore(reason string) bool {
	switch reason {
	case nothingWorkflows, nothingTokens, nothingDeps, nothingPulls, nothingChangesets:
		return true
	}
	return strings.HasPrefix(reason, nothingPeople)
}

func (s Scorecard) platform() (string, error) {
	goos, arch := s.GOOS, s.GOARCH
	if goos == "" {
		goos = runtime.GOOS
	}
	if arch == "" {
		arch = runtime.GOARCH
	}
	if (goos != "linux" && goos != "darwin") || (arch != "amd64" && arch != "arm64") {
		return "", fmt.Errorf("Scorecard is not set up for %s/%s", goos, arch)
	}
	return goos + "_" + arch, nil
}

func (s Scorecard) dir() string {
	if s.Dir != "" {
		return s.Dir
	}
	return filepath.Join(core.Home(), "tools", "scorecard-"+scorecardVersion)
}

func (s Scorecard) url(platform string) string {
	base := s.BaseURL
	if base == "" {
		base = scorecardBase
	}
	return base + "/scorecard_" + scorecardVersion + "_" + platform + ".tar.gz"
}

func (s Scorecard) timeout() time.Duration {
	if s.Timeout > 0 {
		return s.Timeout
	}
	return scorecardTime
}

// missing says whether the binary still has to be downloaded.
func (s Scorecard) missing() bool {
	_, err := os.Lstat(filepath.Join(s.dir(), "scorecard"))
	_, perr := s.platform()
	return perr == nil && errors.Is(err, fs.ErrNotExist)
}

// binary is the path of the pinned binary, downloaded if it is not there, and checked against its pin every time.
func (s Scorecard) binary(ctx context.Context) (string, error) {
	platform, err := s.platform()
	if err != nil {
		return "", err
	}
	pins := s.Pins
	if pins == nil {
		pins = scorecardPins
	}
	pin, ok := pins[platform]
	if !ok {
		return "", fmt.Errorf("Scorecard is not set up for %s", platform)
	}
	path := filepath.Join(s.dir(), "scorecard")
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		if err := s.download(ctx, platform, pin, path); err != nil {
			return "", err
		}
	}
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxBinary {
		return "", fmt.Errorf("%s is not a usable file, so it was not run", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("could not read %s", path)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("could not read %s", path)
	}
	if hex.EncodeToString(h.Sum(nil)) != pin.Binary {
		return "", fmt.Errorf("the saved binary %s was changed: %w", path, errScorecardHash)
	}
	return path, nil
}

// download gets the release tarball, checks it against the pin and keeps only its `scorecard` file, at path.
func (s Scorecard) download(ctx context.Context, platform string, pin ScorecardPin, path string) error {
	ctx, cancel := context.WithTimeout(ctx, s.timeout())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.url(platform), nil)
	if err != nil {
		return errors.New("could not ask for the download")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("the download failed (%w)", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("the download failed (%s)", res.Status)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, maxTarball+1))
	if err != nil {
		return fmt.Errorf("the download failed (%w)", err)
	}
	if len(b) > maxTarball {
		return errors.New("the download is far bigger than Scorecard, so it was not used")
	}
	if sum := sha256.Sum256(b); hex.EncodeToString(sum[:]) != pin.Tarball {
		return fmt.Errorf("the download is not the pinned release: %w", errScorecardHash)
	}
	gz, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return errors.New("the download could not be unpacked")
	}
	for t := tar.NewReader(gz); ; {
		h, err := t.Next()
		if err != nil {
			return errors.New("the download holds no scorecard program")
		}
		if h.Name != "scorecard" || h.Typeflag != tar.TypeReg {
			continue
		}
		return keep(t, path)
	}
}

// keep writes the program to path through a temporary file, so that path is never half written.
func keep(r io.Reader, path string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("could not make %s", dir)
	}
	f, err := os.CreateTemp(dir, "new-*")
	if err != nil {
		return fmt.Errorf("could not write in %s", dir)
	}
	defer os.Remove(f.Name()) // gone once renamed
	n, err := io.Copy(f, io.LimitReader(r, maxBinary+1))
	if err == nil {
		err = f.Chmod(0o700)
	}
	if err == nil {
		err = f.Sync() // a crash must not leave a cut-off file under the final name
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil || n > maxBinary {
		return errors.New("the download could not be unpacked")
	}
	return os.Rename(f.Name(), path)
}

type scorecardCheck struct {
	Name    string   `json:"name"`
	Score   *int     `json:"score"`
	Reason  string   `json:"reason"`
	Details []string `json:"details"`
}

type scorecardAnswer struct {
	Checks []scorecardCheck `json:"checks"`
}

// limited keeps the first max bytes written to it and drops the rest.
type limited struct {
	b   bytes.Buffer
	max int
}

func (l *limited) Write(p []byte) (int, error) {
	l.b.Write(p[:min(len(p), max(0, l.max-l.b.Len()))])
	return len(p), nil
}

// passedOn is what Scorecard gets of this computer's environment besides PATH, when set: how to reach GitHub.
var passedOn = []string{"HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "https_proxy", "http_proxy", "no_proxy", "SSL_CERT_FILE", "SSL_CERT_DIR"}

// run runs the pinned binary on remote. token goes only into its environment; it gets an empty folder to work in and
// nothing else of this computer's environment but PATH and passedOn. That is not a box: it runs as the person.
func (s Scorecard) run(ctx context.Context, remote, token string) (scorecardAnswer, error) {
	var a scorecardAnswer
	if !remoteName.MatchString(remote) {
		return a, errors.New("that is not a GitHub repo name")
	}
	bin, err := s.binary(ctx)
	if err != nil {
		return a, err
	}
	dir, err := os.MkdirTemp("", "hexaship-scorecard-*")
	if err != nil {
		return a, errors.New("could not make a temporary folder")
	}
	defer os.RemoveAll(dir)
	home, tmp := filepath.Join(dir, "home"), filepath.Join(dir, "tmp")
	for _, d := range []string{home, tmp} {
		if err := os.Mkdir(d, 0o700); err != nil {
			return a, errors.New("could not make a temporary folder")
		}
	}
	names := make([]string, len(scorecardChecks))
	for i, c := range scorecardChecks {
		names[i] = c.name
	}
	rctx, cancel := context.WithTimeout(ctx, s.timeout())
	defer cancel()
	cmd := exec.CommandContext(rctx, bin, "--repo", "github.com/"+remote, "--format", "json", "--show-details",
		"--checks", strings.Join(names, ","))
	cmd.Dir = home
	// TMPDIR too: what Scorecard unpacks goes with the folder, also when it is killed.
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "TMPDIR=" + tmp, "GITHUB_AUTH_TOKEN=" + token}
	for _, k := range passedOn {
		if v, ok := os.LookupEnv(k); ok {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	cmd.WaitDelay = time.Second
	out, said := &limited{max: maxOutput}, &limited{max: maxOutput}
	cmd.Stdout, cmd.Stderr = out, said
	runErr := cmd.Run()
	// ctx first: when the whole check's time is up, rctx's is too.
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return a, errors.New("the repo check ran out of time before it finished")
	}
	if ctx.Err() == nil && errors.Is(rctx.Err(), context.DeadlineExceeded) {
		return a, fmt.Errorf("it did not finish within its own %s", s.timeout())
	}
	if rctx.Err() != nil {
		return a, errors.New("it was stopped")
	}
	cut := func(b []byte) []byte {
		if token == "" {
			return b
		}
		return bytes.ReplaceAll(b, []byte(token), []byte("[hidden]"))
	}
	// It exits with an error when one check failed, and still prints the others.
	if json.NewDecoder(bytes.NewReader(cut(out.b.Bytes()))).Decode(&a) != nil || len(a.Checks) == 0 {
		lines := strings.Split(strings.TrimSpace(string(cut(said.b.Bytes()))), "\n")
		last := lines[len(lines)-1]
		if last == "" && runErr != nil {
			last = runErr.Error()
		}
		if len(last) > maxLine {
			last = strings.ToValidUTF8(last[:maxLine], "") + "..."
		}
		return scorecardAnswer{}, fmt.Errorf("it gave no usable answer (%s)", last)
	}
	return a, nil
}

// scorecardFindings makes one finding of each check, and a note of each that had nothing to score. err is why it could not run.
func scorecardFindings(a scorecardAnswer, err error) (out []Finding, notes []string) {
	if err != nil {
		fix := "Run `hexaship doctor --repo` again; if it stays, run `gh auth status` and check this computer can reach github.com."
		switch {
		case errors.Is(err, errScorecardHash):
			fix = "Delete the tools folder in ~/.hexaship and run it again; if the hash is still wrong, do not run that download."
		case strings.Contains(err.Error(), "not set up for"):
			fix = "Run the repo check on Linux or macOS, on amd64 or arm64."
		}
		return []Finding{{ID: IDScorecard, Status: Unknown, Fact: "Scorecard could not run: " + err.Error(),
			Why: "Its checks of workflows, branch rules and reviews are not known.", Fix: fix}}, nil
	}
	for _, c := range scorecardChecks {
		f := Finding{ID: c.id, Admin: c.id == IDScorecardProtection || c.id == IDScorecardReview,
			Evidence: []string{}, Source: SourceScorecard, Standard: "OpenSSF Scorecard " + c.name}
		page := scorecardDocs + strings.ToLower(c.name)
		score, reason, details := -1, "", []string(nil)
		i := slices.IndexFunc(a.Checks, func(x scorecardCheck) bool { return x.Name == c.name })
		if i >= 0 && a.Checks[i].Score != nil {
			score, reason, details = *a.Checks[i].Score, a.Checks[i].Reason, a.Checks[i].Details
		} else {
			reason = "Scorecard said nothing about it"
		}
		switch {
		case score == -1 && nothingToScore(reason):
			notes = append(notes, plain("Scorecard had nothing to score for "+c.name+": "+reason))
			continue
		case score == 10:
			f.Status = OK
		case score >= 0 && score < 10 && c.id == IDScorecardWorkflow:
			f.Status = Fail
		case score >= 0 && score < 10:
			f.Status = Warn
		default:
			f.Status = Unknown
		}
		f.Fact = "Scorecard " + c.name + ": " + reason
		if score >= 0 && score <= 10 {
			f.Fact += fmt.Sprintf(" (%d of 10)", score)
		}
		if f.Status != OK {
			f.Why, f.Fix = c.why, c.fix
		}
		warnFirst := slices.Clone(details)
		slices.SortStableFunc(warnFirst, func(a, b string) int {
			rank := func(s string) int {
				if strings.HasPrefix(s, "Warn:") {
					return 0
				}
				return 1
			}
			return rank(a) - rank(b)
		})
		for _, d := range warnFirst[:min(3, len(warnFirst))] {
			if len(d) > maxLine {
				d = strings.ToValidUTF8(d[:maxLine], "") + "..."
			}
			f.Evidence = append(f.Evidence, d)
		}
		f.Evidence = append(f.Evidence, page)
		out = append(out, f)
	}
	return out, notes
}

// startScorecard runs Scorecard beside the rest of the check. The returned function waits for it and adds what it found.
func (c Checker) startScorecard(ctx context.Context, remote string, say func(string)) (add func(*Report), stop func()) {
	if c.Scorecard == nil {
		return func(*Report) {}, func() {}
	}
	s := *c.Scorecard
	if s.missing() {
		say("Downloading OpenSSF Scorecard " + scorecardVersion + " (once, about 30 MB).")
	}
	say("Running OpenSSF Scorecard with your gh sign-in.")
	ctx, cancel := context.WithCancel(ctx)
	var a scorecardAnswer
	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		var token string
		if _, err = s.platform(); err != nil {
			return
		}
		if token, err = c.GitHub.OwnToken(ctx); err != nil || token == "" {
			err = errors.New("gh gave no sign-in to run it with")
			return
		}
		a, err = s.run(ctx, remote, token)
	}()
	return func(r *Report) {
		<-done
		found, notes := scorecardFindings(a, err)
		r.add(found...)
		r.Notes = append(r.Notes, notes...)
	}, func() { cancel(); <-done }
}
