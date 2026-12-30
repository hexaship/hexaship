package learn

import (
	"path"
	"regexp"
	"strings"
)

// part is one command of a line of shell, with the folder it runs in.
type part struct {
	text string
	dir  string // relative to the repo root; "" is the root, unknownDir cannot be told
	soft bool   // what comes after it (|| or a pipe) hides whether it failed
}

const (
	unknownDir = "?"
	expression = "__expr__" // stands for a ${{ … }} that only GitHub can fill in
)

var (
	expressions = regexp.MustCompile(`\$\{\{.*?\}\}`)
	leading     = regexp.MustCompile(`^(?:(?:then|do|else|if|time|!|\{)\s+)+`)
)

// split reads a line of shell, run in start, into its commands, following cd and ( … ); end is the folder it leaves behind. Quotes and $( … ) are kept whole. It is not a shell:
// it reads enough to know what a CI step or a proposed command runs, and where.
func split(line, start string) ([]part, string) {
	line = expressions.ReplaceAllString(line, expression)
	var (
		out    []part
		b      strings.Builder
		dir    = start
		outer  []string // the folders to go back to at each )
		quote  byte
		nested int // inside $( … ) or ${ … }
	)
	flush := func(soft bool) {
		text := leading.ReplaceAllString(strings.TrimSpace(b.String()), "")
		b.Reset()
		words := strings.Fields(text)
		switch {
		case len(words) == 0, words[0] == "}":
		case words[0] == "cd" || words[0] == "pushd":
			dir = enter(dir, words[1:])
		default:
			out = append(out, part{strings.Join(words, " "), dir, soft})
		}
	}
	for i := 0; i < len(line); i++ {
		c := line[i]
		next := byte(0)
		if i+1 < len(line) {
			next = line[i+1]
		}
		switch {
		case quote != 0:
			b.WriteByte(c)
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
			b.WriteByte(c)
		case c == '$' && (next == '(' || next == '{'):
			nested++
			b.WriteByte(c)
			b.WriteByte(next)
			i++
		case nested > 0:
			if c == '(' || c == '{' {
				nested++
			} else if c == ')' || c == '}' {
				nested--
			}
			b.WriteByte(c)
		case c == '#' && (i == 0 || line[i-1] == ' '):
			i = len(line)
		case c == '(' && strings.TrimSpace(b.String()) == "":
			outer = append(outer, dir)
		case c == ')':
			flush(false)
			if n := len(outer); n > 0 {
				dir, outer = outer[n-1], outer[:n-1]
			}
		case c == '>': // a redirect, and what it goes to, is not part of the command
			s := strings.TrimRight(b.String(), "012&")
			b.Reset()
			b.WriteString(s)
			for i+1 < len(line) && strings.IndexByte(">& ", line[i+1]) >= 0 {
				i++
			}
			for i+1 < len(line) && strings.IndexByte(" ;&|)", line[i+1]) < 0 {
				i++
			}
		case c == ';':
			flush(false)
		case c == '&' || c == '|':
			double := next == c
			flush(c == '|')
			if double {
				i++
			}
		default:
			b.WriteByte(c)
		}
	}
	flush(false)
	return out, dir
}

// enter is the folder after cd.
func enter(dir string, args []string) string {
	if len(args) != 1 || dir == unknownDir {
		return unknownDir
	}
	to := strings.Trim(args[0], `"'`)
	if strings.ContainsAny(to, "$~") || strings.Contains(to, expression) || path.IsAbs(to) {
		return unknownDir
	}
	return inside(path.Join(dir, to))
}

// inside is a folder of the repo as this package names it.
func inside(dir string) string {
	switch dir = path.Clean(dir); {
	case dir == ".":
		return ""
	case dir == ".." || strings.HasPrefix(dir, "../") || path.IsAbs(dir):
		return unknownDir
	}
	return dir
}
