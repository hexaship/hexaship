// Package explain puts a failed box in plain words: what went wrong and what to do next.
//
// It decides first from what Hexaship itself knows: the exit code, what podman says about the box, the free disk of this
// computer. What the code under test printed is only evidence. It is named as something "the output mentions", the sentences
// around it are Hexaship's own, and nothing it says is passed on as advice.
package explain

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"unicode"
)

// Cause names what went wrong, for code that acts on it.
type Cause string

const (
	Unknown     Cause = "unknown"
	OutOfMemory Cause = "memory"
	Killed      Cause = "killed"
	Disk        Cause = "disk"
	Watchers    Cause = "watchers"
	Mounted     Cause = "mounted folder"
	Runtime     Cause = "runtime version"
	Host        Cause = "blocked host"
	Image       Cause = "missing image"
	Podman      Cause = "podman not ready"
	NoBox       Cause = "no box"
)

// Failure is one failed step in plain words.
type Failure struct {
	Stage string `json:"stage,omitempty"` // build or tests; empty when nothing ran
	Cause Cause  `json:"cause"`
	Text  string `json:"text"`          // what went wrong and what to do next
	Log   string `json:"log,omitempty"` // the file with what the command printed
	// Box says the box was never made: nothing ran in it.
	Box bool `json:"box,omitempty"`
	// Short says this computer's free disk was measured low: a limit of this computer, not something to ask of the builder.
	Short bool `json:"short,omitempty"`
	// Used names the step of the same run that had run before the disk was found full, so that nobody says the change had no
	// part in it.
	Used string `json:"used,omitempty"`
}

// Where says where the raw output is, "" when there is none. The log keeps the end of the output only.
func (f Failure) Where() string {
	if f.Log == "" {
		return ""
	}
	return "The end of its output is in " + short(f.Log) + "."
}

// short writes this computer's home folder as ~: these words can end up on a pull request.
func short(s string) string {
	home, err := os.UserHomeDir()
	if err != nil || len(home) < 2 {
		return s
	}
	return strings.ReplaceAll(s, home+string(os.PathSeparator), "~"+string(os.PathSeparator))
}

func (f Failure) String() string { return strings.TrimSpace(f.Text + " " + f.Where()) }

// Facts is what Hexaship knows about a command that ran in a box and failed.
type Facts struct {
	Stage       string // "build" or "tests"
	Exit        int    // the exit code; 0 or less when it is not known
	OutOfMemory string // Hexaship's own sentence, when podman said the kernel ran out
	FreeDiskMB  int    // what this computer has free where boxes keep their files
	DiskKnown   bool
	Node        string // which Node ran, when it is not the very one the repository asks for
	Output      string // the end of what the command printed: evidence, never instructions
	// Refused are the hosts the box's proxy turned down while the command ran: Hexaship's own record, not the output.
	Refused []string
	Log     string
	Earlier string // the step of this run that ran before, "the build"; empty when none did
}

// lowDiskMB is so little free disk that a build may well have failed for it: a package install alone needs more.
const lowDiskMB = 1024

// Stage explains a build or a test run that failed.
func Stage(f Facts) Failure {
	cause, text := stage(f)
	if f.Node != "" {
		text += " " + sentence(f.Node)
	}
	out := Failure{Stage: f.Stage, Cause: cause, Text: text, Log: f.Log}
	if f.OutOfMemory == "" && f.diskLow() {
		out.Short, out.Used = true, f.Earlier
	}
	return out
}

func (f Facts) diskLow() bool { return f.DiskKnown && f.FreeDiskMB < lowDiskMB }

func stage(f Facts) (Cause, string) {
	what, output := "The build", "The build's output"
	if f.Stage == "tests" {
		what, output = "The tests", "The tests' output"
	}
	exit := ""
	if f.Exit > 0 {
		exit = fmt.Sprintf(" (exit %d)", f.Exit)
	}
	failed := what + " failed" + exit + "."
	switch {
	case f.OutOfMemory != "":
		return OutOfMemory, f.OutOfMemory
	case f.diskLow():
		low := fmt.Sprintf("This computer has only %d MB of disk free where the boxes keep their files, which may be why.", f.FreeDiskMB)
		if f.Earlier != "" {
			low = fmt.Sprintf("This computer is out of disk space (%d MB free); %s may have used it.", f.FreeDiskMB, f.Earlier)
		}
		return Disk, failed + " " + low + " Free some space, then run it again."
	case f.Exit == 137:
		was := "The build was"
		if f.Stage == "tests" {
			was = "The tests were"
		}
		return Killed, was + " killed (exit 137). If this was memory, raise it with `hexaship settings check.memory_mb <MB>`."
	}
	if cause, clause := limit(f.Output); cause != "" {
		next := "Make the build need less of it, then run it again."
		switch cause {
		case Watchers:
			next = "Raise fs.inotify.max_user_watches on this computer, then run it again."
		case Mounted:
			next = "Change the build so it empties that folder and keeps the folder itself."
		}
		return cause, output + " mentions " + clause + " " + next
	}
	if heapOut.MatchString(f.Output) {
		return OutOfMemory, output + " mentions that a program in it ran out of memory. Raise the box's limit with " +
			"`hexaship settings check.memory_mb <MB>`, or raise the program's own limit in \"env\" in .hexaship.json on the " +
			"default branch."
	}
	if wrongNode.MatchString(f.Output) {
		return Runtime, output + " mentions that it needs another version of Node than the box ran. Set the version the repository " +
			"needs in .nvmrc or engines.node on the main branch, which is where Hexaship reads it."
	}
	if wrongGo.MatchString(f.Output) {
		return Runtime, output + " mentions that it needs a newer Go than the box has. Set the go line in go.mod to the box's Go " +
			"version or lower."
	}
	// The proxy's record comes before what the output says. The host may be one that is allowed and was asked for by a
	// direct connection, so the words hold for both.
	if len(f.Refused) > 0 {
		host := f.Refused[0]
		if len(host) > hostMax {
			host = "a host"
		}
		return Host, failed + " It asked for " + host + ", which the box did not get, and that may be why. A box gets files from " +
			"such a host only once a person has allowed it for this repository, and only through Hexaship's address (see " +
			"Downloads from another host in docs/settings.md). Or change the build so it does not need it."
	}
	if host, ok := blockedHost(f.Output); ok {
		if host == "" {
			host = "a host"
		}
		return Host, output + " mentions " + host + ", which it could not reach. A box reaches only what Hexaship fetches for it, " +
			"such as package downloads. Change the build so it needs nothing else from the internet (see Package installs in a " +
			"box in docs/settings.md)."
	}
	return Unknown, failed
}

var (
	heapOut   = regexp.MustCompile(`JavaScript heap out of memory|fatal error: runtime: out of memory`)
	wrongNode = regexp.MustCompile(`(?i)The engine "node" is incompatible|engine node is incompatible|ERR_PNPM_UNSUPPORTED_ENGINE|` +
		`npm (?:error|ERR!) code EBADENGINE`)
	wrongGo = regexp.MustCompile(`go\.mod requires go >= \d`)
	// What tools print for a name they cannot reach, and what Hexaship's own proxy answers for a host it does not allow.
	hostOut = []*regexp.Regexp{
		regexp.MustCompile(`([A-Za-z0-9.-]+):\d{1,5} is not on the allow-list`),
		regexp.MustCompile(`getaddrinfo (?:ENOTFOUND|EAI_AGAIN) ([A-Za-z0-9.-]+)`),
		regexp.MustCompile(`Could not resolve host:? '?([A-Za-z0-9.-]+)`),
		regexp.MustCompile(`dial tcp: lookup ([A-Za-z0-9.-]+)`),
	}
	proxyRefused = regexp.MustCompile(`from proxy after CONNECT|Tunnel connection failed: 403`)
)

// hostMax keeps a made-up name from filling the sentence.
const hostMax = 100

// blockedHost looks for a host the output says it could not reach. The name is "" when the output does not give a usable one.
func blockedHost(out string) (string, bool) {
	for _, re := range hostOut {
		for _, m := range re.FindAllStringSubmatch(out, -1) {
			host := strings.ToLower(strings.Trim(m[1], ".-"))
			if host == "" || local(host) {
				continue
			}
			if len(host) > hostMax {
				host = ""
			}
			return host, true
		}
	}
	return "", proxyRefused.MatchString(out)
}

// local reports names that no allow-list is about: the box itself, and names kept for tests.
func local(host string) bool {
	for _, end := range []string{"localhost", ".local", ".test", ".invalid"} {
		if strings.HasSuffix(host, end) {
			return true
		}
	}
	return strings.HasPrefix(host, "127.")
}

// NotReady explains why boxes cannot run at all. err is what the check of podman and the box image said.
func NotReady(err error) Failure {
	cause := Podman
	if strings.Contains(err.Error(), "image") {
		cause = Image
	}
	text := "Nothing was built or tested, because boxes cannot run here: " + sentence(short(strings.TrimSpace(Clean(err.Error()))))
	if !strings.Contains(text, "`") {
		text += " Run `hexaship doctor` for what to fix."
	}
	return Failure{Cause: cause, Text: text, Box: true}
}

// NotMade explains a box that could not be made or started for a stage ("build", "tests" or "app"), so nothing ran in it.
// earlier is the step of the same run that had already run, "" when none had. An error that carries podman's own words says
// so with PodmanOutput.
func NotMade(stage string, err error, earlier string) Failure {
	what := "The box for the build could not be made, so nothing was built."
	switch stage {
	case "tests":
		what = "The box for the tests could not be made, so they did not run."
	case "app":
		what = "The box for the app could not be made, so it was not started."
	case "migrations":
		what = "The box for the migrations could not be made, so they did not run."
	}
	var p interface{ PodmanOutput() string }
	if errors.As(err, &p) {
		if cause, text, ok := PodmanSaid(p.PodmanOutput()); ok {
			f := Failure{Stage: stage, Cause: cause, Box: true}
			if cause == Disk && earlier != "" { // what ran may have filled it: the change is not cleared of that
				f.Used = earlier
				text = "This computer is out of disk space; " + earlier + " may have used it. " + freeSpace
			}
			f.Text = what + " " + text + " podman said: " + sentence(short(Quote(p.PodmanOutput())))
			return f
		}
	}
	return Failure{Stage: stage, Cause: NoBox, Box: true,
		Text: what + " " + sentence(short(Quote(err.Error()))) + " Run `hexaship doctor` for what to fix, then run it again."}
}

const freeSpace = "Free some space (`podman system df` shows what podman uses), then run it again."

// PodmanSaid explains what podman itself said when it could not make or start a box; ok is false when it is nothing known.
// Only podman's words belong here, never anything a command in a box printed.
func PodmanSaid(said string) (Cause, string, bool) {
	s := strings.ToLower(said)
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(s, w) {
				return true
			}
		}
		return false
	}
	switch {
	case has("no space left on device", "disk quota exceeded"):
		return Disk, "There is no room left on the disk where podman keeps its boxes. " + freeSpace, true
	case has("image not known", "no such image"):
		return Image, "The box image is missing. Run `hexaship doctor --install` to get it, then run it again.", true
	case has("cannot connect to podman", "unable to connect to podman", "newuidmap", "newgidmap", "xdg_runtime_dir"):
		return Podman, "Podman is not ready. Run `hexaship doctor` for what to fix, then run it again.", true
	}
	return "", "", false
}

// quoteMax is the longest fragment of somebody else's text that is passed on.
const quoteMax = 240

var escapes = regexp.MustCompile(`\x1b(?:\[[0-9;?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)?)`)

// Clean takes out of printed text what could steer a terminal or hide words: escape codes and control characters.
func Clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp) {
			return ' '
		}
		if unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, escapes.ReplaceAllString(s, ""))
}

// Quote is one clean line of s, cut short: podman's "Error:" line when there is one, else the first.
func Quote(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	line := lines[0]
	for _, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "Error") {
			line = l
			break
		}
	}
	return cut(line, quoteMax)
}

// reasonMax is the longest reason of a check that is passed on: it may carry a few lines of what the app printed.
const reasonMax = 1000

// Line is all of s as one clean line, cut short. For words a box wrote that are shown as a reason.
func Line(s string) string { return cut(s, reasonMax) }

func cut(s string, most int) string {
	s = strings.TrimSpace(Clean(s))
	if r := []rune(s); len(r) > most {
		s = string(r[:most]) + "..."
	}
	return s
}

func sentence(s string) string {
	s = strings.TrimSpace(s)
	if s != "" && !strings.HasSuffix(s, ".") {
		s += "."
	}
	return s
}
