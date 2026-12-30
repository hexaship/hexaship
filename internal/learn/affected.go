package learn

import (
	"regexp"
	"slices"
	"strings"
)

// CI often builds and tests only what a pull request changed, by asking git. A box has the files and no history, so such a
// command is taken for the whole repo, and its source says so.
const affectedNote = " (affected-only in CI; the box has no git history, so every package is built and tested)"

var (
	segments     = regexp.MustCompile(`[^;&|]+`)
	gitFilter    = regexp.MustCompile(`\s+(?:--filter|-F)(?:=|\s+)(?:"(?:\.\.\.)?\^?\[[^"]*"|'(?:\.\.\.)?\^?\[[^']*'|(?:\.\.\.)?\^?\[[^\]]*\](?:\.\.\.)?)`)
	affectedFlag = regexp.MustCompile(`\s+--affected(?:=[^\s)]*)?([\s)]|$)`)
	nxAffected   = regexp.MustCompile(`\bnx(@\S+)?\s+affected(?::([\w-]+))?`)
	nxRange      = regexp.MustCompile(`\s+--(?:base|head)(?:=|\s+)[^\s)]+|\s+--(?:uncommitted|untracked)\b`)
	takesRange   = regexp.MustCompile(`^\(*(?:pnpm|turbo|yarn|npm|bun|bunx)(?:@\S+)?$`)
	rangeVars    = regexp.MustCompile(`\b(?:TURBO_SCM_BASE|TURBO_SCM_HEAD|NX_BASE|NX_HEAD)=\S*\s+`)
)

// gitRange says a filter's value picks packages by what git says changed, and names none: [ref], ...[ref].
func gitRange(v string) bool {
	return strings.HasPrefix(strings.TrimPrefix(strings.TrimPrefix(unquote(v), "..."), "^"), "[")
}

// wholeRepo is a line of shell with what holds its commands to the changed packages taken out. In a monorepo pnpm, which
// without a filter runs the top package only, is told to run every one.
func wholeRepo(line string, monorepo bool) string {
	return segments.ReplaceAllStringFunc(line, func(s string) string {
		out, words := s, strings.Fields(s)
		// --filter, -F and --affected mean something else to other programs, as in grep -F '[x]'.
		if slices.ContainsFunc(words, func(w string) bool { return takesRange.MatchString(w) }) {
			out = affectedFlag.ReplaceAllString(gitFilter.ReplaceAllString(s, ""), "$1")
		}
		if out != s && monorepo && slices.Contains(words, "pnpm") && !slices.Contains(words, "turbo") && !slices.Contains(words, "nx") &&
			!slices.Contains(words, "-r") && !slices.Contains(words, "--recursive") && !slices.Contains(words, "install") {
			out = strings.Replace(out, "pnpm", "pnpm -r", 1)
		}
		if nxAffected.MatchString(out) {
			out = nxAffected.ReplaceAllStringFunc(out, func(m string) string {
				g := nxAffected.FindStringSubmatch(m)
				if g[2] != "" { // nx affected:test
					return "nx" + g[1] + " run-many -t " + g[2]
				}
				return "nx" + g[1] + " run-many"
			})
			out = nxRange.ReplaceAllString(out, "")
		}
		if out != s {
			out = rangeVars.ReplaceAllString(out, "")
		}
		return out
	})
}

// WholeRepo is a proposed line with every affected-only command in it made to run over the whole repo.
func (l Learned) WholeRepo(line string) string { return wholeRepo(line, len(l.repo.members) > 0) }

// unaffected is the whole-repo form of an affected-only command of CI.
func (r repo) unaffected(verb string, f found) found {
	f.affected, f.from = false, f.from+affectedNote
	switch f.tool {
	case "nx": // one target at a time, as for turbo
		if r.manager != "" && len(f.refs) == 0 && f.dir == "" {
			f.text = execute[r.manager] + " nx run-many -t " + f.script
			return f
		}
	case "npm", "pnpm", "yarn", "bun":
		if verb != Install && len(r.members) > 0 && len(f.refs) == 0 && f.dir == "" {
			if text := r.everywhere(f.script); text != "" {
				f.text = text
				return f
			}
		}
	}
	f.text = strings.Join(strings.Fields(wholeRepo(f.text, len(r.members) > 0)), " ")
	return f
}
