package check

// A build or test that asked for a host Hexaship does not fetch from: what is noted about it, and what the person reads.
// Only a person allows a host (`hexaship allow-host`, or the dashboard).

import (
	"fmt"
	"slices"
	"strings"

	"github.com/hexaship/hexaship/internal/box"
)

// repoName is the file in a check's folder that names the repo being checked.
const repoName = "repo"

// Blocked is one host a step asked for and was not given.
type Blocked struct {
	Host    string `json:"host"`
	Step    string `json:"step"`    // build or tests
	Command string `json:"command"` // the step's command, from the check settings
	Method  string `json:"method,omitempty"`
	Path    string `json:"path,omitempty"`
}

// AllowCommand is what a person types to allow host. Question and Note quote it in backticks, which nothing a box or a
// build wrote can add to them: it is also how a job's reason is known to ask about that host.
func AllowCommand(host string) string { return "hexaship allow-host " + host }

// What says what tried to reach the host: the command and step, and the file asked for when it could be seen.
func (b Blocked) What() string {
	cmd := []rune(strings.Join(strings.Fields(strings.ReplaceAll(b.Command, "`", "'")), " "))
	if len(cmd) > 80 {
		cmd = append(cmd[:77], []rune("...")...)
	}
	s := "`" + string(cmd) + "` in the " + b.Step + " step"
	if b.Path != "" {
		s += ", " + b.Method + " `" + b.Path + "`"
	}
	return s
}

// blocked keeps each host once, from the step that asked first, and says it in the run's output.
func (r *runner) blocked(step, command string, list []box.Blocked) {
	for _, x := range list {
		if slices.ContainsFunc(r.res.BlockedHosts, func(b Blocked) bool { return b.Host == x.Host }) {
			continue
		}
		b := Blocked{Host: x.Host, Step: step, Command: command, Method: x.Method, Path: x.Path}
		r.res.BlockedHosts = append(r.res.BlockedHosts, b)
		fmt.Fprintf(r.w, "BLOCKED  %s: tried by %s; nothing was downloaded from it. Only you can allow it: `hexaship allow-host %s`\n",
			b.Host, b.What(), b.Host)
	}
}

// Meaning is what allowing host means, in the words the person reads before their yes, and that a yes may not be enough.
func Meaning(repo, host string) string {
	return fmt.Sprintf("Hexaship will download files from %s for the builds and tests of %s; the only thing from the box it sends "+
		"there is the address of each file (no headers, no query, no body). Anyone who can change the repository's build can then "+
		"make it download from %s, and can put words of their own in those addresses. A yes may not be enough. %s",
		host, repo, host, HowToUse(host))
}

// HowToUse says how a build gets an allowed host's files: a box has no connection to the host itself.
func HowToUse(host string) string {
	return fmt.Sprintf("The build has to fetch through Hexaship's address, %s, instead of https://%s/: set that in the \"env\" or "+
		"\"build\" of .hexaship.json on the default branch (or this computer's settings); an edit in the change is ignored. A tool "+
		"with no setting for its download address still fails.", box.HostURL(host), host)
}

// Question asks the person about the hosts in list, none of them allowed for repo.
func Question(repo string, list []Blocked) string {
	var said []string
	for _, b := range list {
		said = append(said, fmt.Sprintf("The build tried to reach %s (%s), which Hexaship does not fetch from. Nothing was "+
			"downloaded from it. To allow it for %s only, run `%s` at a terminal in the repo, or use the "+
			"dashboard. %s", b.Host, b.What(), repo, AllowCommand(b.Host), Meaning(repo, b.Host)))
	}
	return strings.Join(said, " ")
}

// Note is the short word about a host that was asked about before, or that is allowed and was not asked for the right way.
func Note(repo string, b Blocked, allowed bool) string {
	if allowed {
		return fmt.Sprintf("%s is allowed for %s, but the build tried to connect to it directly, which a box cannot do. %s",
			b.Host, repo, HowToUse(b.Host))
	}
	return fmt.Sprintf("The build also tried to reach %s, which is not allowed for %s (`%s` allows it).",
		b.Host, repo, AllowCommand(b.Host))
}
