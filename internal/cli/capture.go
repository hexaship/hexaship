package cli

import (
	"bytes"
	"errors"
	"strconv"
	"strings"

	"github.com/hexaship/hexaship/internal/agent"
)

// `claude setup-token` prints the token it makes. Setup runs it on a pseudo terminal of its own, so that it can read the token
// and keep it off the screen. Here is what is done with what claude prints; capture_unix.go runs it.

var (
	errCannotCapture = errors.New("cannot run claude on a terminal of Hexaship's own")
	errNoToken       = errors.New("claude printed no token")
	errHidden        = errors.New("the token was hidden and could not be read")
	errClaudeFailed  = errors.New("`claude setup-token` did not finish. Run `hexaship setup` again.")
)

// hideFrom is what ends the mirroring, looked for with escapes, spaces and line breaks taken out. None is secret: the start of
// every token, the same without the two letters a stray escape just before it takes, and the heading claude puts above it, in
// case the token is drawn in pieces that hide its start.
var hideFrom = []string{"sk-ant-", "ant-oat", "YourOAuthtoken"}

// fullToken is how long the tokens are: a shorter one has more of itself on the next row.
const fullToken = 108

const hiddenNote = "\x1b[0m\r\n[token captured]\r\n"

// ansi follows escape sequences across reads.
type ansi struct {
	state  int
	params []byte
}

const (
	plain = iota
	escape
	csi
	str     // OSC, DCS, APC, PM and SOS, up to BEL or ESC \
	strEnd  // an ESC inside one
	charset // one more byte
)

// next takes one byte. text says it is printed or a control such as a line break; final, when not 0, ends a CSI sequence.
func (s *ansi) next(c byte) (text bool, final byte) {
	if s.state == strEnd {
		if c == '\\' {
			s.state = plain
			return false, 0
		}
		s.state = escape // not the end of it: the ESC starts a sequence of its own
	}
	if c == 0x1b { // starts over wherever it comes
		if s.state == str {
			s.state = strEnd
		} else {
			s.state = escape
		}
		return false, 0
	}
	switch s.state {
	case plain:
		return true, 0
	case escape:
		switch c {
		case '[':
			s.state, s.params = csi, s.params[:0]
		case ']', 'P', '_', '^', 'X':
			s.state = str
		case '(', ')':
			s.state = charset
		default:
			s.state = plain
		}
	case csi:
		if c >= 0x40 && c <= 0x7e {
			s.state = plain
			return false, c
		}
		if len(s.params) < 64 {
			s.params = append(s.params, c)
		}
	case str:
		if c == 7 {
			s.state = plain
		}
	case charset:
		s.state = plain
	}
	return false, 0
}

// screen passes on what claude prints until a token is about to show, then nothing more. OSC and the like are never passed on:
// a window title or a clipboard write could carry the token, and claude's questions need none of them. A read can end
// anywhere: what was seen is remembered, and all that can reach the screen before a match is complete is public.
type screen struct {
	ansi   ansi
	seen   []byte // the last printed characters, without spaces
	held   bool   // an ESC not yet passed on: what follows says whether it is
	hidden bool
}

// filter returns what of chunk may be shown.
func (s *screen) filter(chunk []byte) []byte {
	if s.hidden {
		return nil
	}
	var out []byte
	at := make([]int, len(s.seen)) // where in out each of seen is, 0 for one from an earlier read
	for _, c := range chunk {
		before := s.ansi.state
		text, _ := s.ansi.next(c)
		switch s.ansi.state {
		case str:
			s.held = false
			continue
		case escape, strEnd:
			s.held = true // a second ESC in a row replaces the first
			continue
		}
		if before == str || before == strEnd && c == '\\' { // the end of what was dropped
			s.held = false
			continue
		}
		if s.held {
			s.held = false
			out = append(out, 0x1b)
		}
		out = append(out, c)
		if !text || c <= ' ' || c >= 0x7f {
			continue
		}
		s.seen, at = append(s.seen, c), append(at, len(out)-1)
		for _, mark := range hideFrom {
			if bytes.HasSuffix(s.seen, []byte(mark)) {
				s.hidden = true
				return append(out[:at[len(at)-len(mark)]], hiddenNote...)
			}
		}
		if len(s.seen) > 64 {
			s.seen, at = s.seen[32:], at[32:]
		}
	}
	return out
}

// lines is what claude printed as rows of text: escapes gone, cursor moves made into the spaces and line breaks they stand for.
func lines(out []byte) []string {
	var s ansi
	var rows []string
	var row []byte
	returned := false
	end := func() { rows, row, returned = append(rows, string(row)), row[:0], false }
	for _, c := range out {
		text, final := s.next(c)
		n := 1
		if final != 0 {
			first, _, _ := strings.Cut(string(s.params), ";")
			if v, err := strconv.Atoi(first); err == nil && v > 0 {
				n = min(v, 500)
			}
		}
		switch {
		case final == 'C':
			row = append(row, strings.Repeat(" ", n)...)
		case final == 'B' || final == 'E':
			for range min(n, 3) {
				end()
			}
		case final == 'H' || final == 'f' || final == 'd':
			end()
		case final == 'G' && n == 1:
			returned = true
		case final == 'G':
			row = append(row, ' ')
		case !text:
		case c == '\n':
			end()
		case c == '\r':
			returned = true
		case c >= ' ' && c != 0x7f:
			if returned && len(row) > 0 { // drawn over: not a continuation of what was there
				end()
			}
			returned = false
			row = append(row, c)
		}
	}
	end()
	return rows
}

// findToken is the token in what claude printed, or "" when there is none or it is in doubt: a saved token is never a guess. A
// token wider than the terminal comes on several rows: the next row is joined on while the token is not yet its full length,
// and only when it holds nothing but token characters. A row starting with token characters under a full-length token may
// continue a longer one: in doubt. Two tokens that differ cannot both be it.
func findToken(out []byte) string {
	rows := lines(out)
	found := ""
	for i, row := range rows {
		start := strings.Index(row, "sk-ant-oat")
		if start < 0 {
			continue
		}
		rest := strings.TrimRight(row[start:], " ")
		token := rest[:tokenChars(rest)]
		if token == rest {
			for _, below := range rows[i+1:] {
				part := strings.TrimSpace(below)
				if part == "" || strings.HasPrefix(part, "sk-ant-") {
					break
				}
				n := tokenChars(part)
				if len(token) >= fullToken {
					if n > 0 { // a row that starts with token characters may continue a longer token: in doubt
						return ""
					}
					break
				}
				if n != len(part) {
					break
				}
				token += part
			}
		}
		if agent.WholeSetupToken(token) && strings.Count(token, "sk-ant-") == 1 {
			if found != "" && found != token {
				return ""
			}
			found = token
		}
	}
	return found
}

// tokenChars is how many characters at the start of s can be part of a token.
func tokenChars(s string) int {
	for i := range len(s) {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return i
		}
	}
	return len(s)
}
