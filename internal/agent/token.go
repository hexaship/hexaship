package agent

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/scrub"
)

// claude runs in a box with a token the person made for this with `claude setup-token`, never with their own login: Hexaship does
// not open claude's login file, sign anyone in or renew anything. The token stays on this computer: the box gets a placeholder and
// the relay adds the token to each model call it lets through (ARCHITECTURE.md, rule 3).

// ClaudeTokenPath is where the person's token is kept on this computer.
func ClaudeTokenPath() string { return filepath.Join(core.Home(), "claude.token") }

var setupToken = regexp.MustCompile(`^sk-ant-oat[A-Za-z0-9_-]{8,500}$`)

// SetupTokenShape matches the start of any token from `claude setup-token`: the one saved now, one saved before or someone
// else's. Real ones are about 108 characters long; short made-up ones, as in tests, do not match. A match is SetupTokenSpan long.
var SetupTokenShape = regexp.MustCompile(`sk-ant-oat[0-9]{2}-[A-Za-z0-9_-]{80}`)

// SetupTokenSpan is the length of every match of SetupTokenShape.
const SetupTokenSpan = len("sk-ant-oat01-") + 80

// wholeSetupToken is one entire token and nothing else, at least as long as the real ones (108): any shorter is a cut one.
var wholeSetupToken = regexp.MustCompile(`^sk-ant-oat[0-9]{2}-[A-Za-z0-9_-]{95,400}$`)

// WholeSetupToken says whether s is all of a token from `claude setup-token`, for checking a paste.
func WholeSetupToken(s string) bool { return wholeSetupToken.MatchString(s) }

// No error here may hold any part of the file.
func parseToken(b []byte) (string, error) {
	t := strings.TrimSpace(string(b))
	if !setupToken.MatchString(t) {
		return "", errors.New("that is not one token from `claude setup-token` (it starts with sk-ant-oat, on a line of its own)")
	}
	return t, nil
}

// SaveClaudeToken keeps the token read from in, readable by the person alone.
func SaveClaudeToken(in io.Reader) error {
	b, err := io.ReadAll(io.LimitReader(in, 4096))
	if err != nil {
		return fmt.Errorf("could not read the token: %w", err)
	}
	t, err := parseToken(b)
	if err != nil {
		return err
	}
	scrub.Add(t)
	if err := os.MkdirAll(core.Home(), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(core.Home(), ".claude.token-*") // made 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.WriteString(t + "\n"); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), ClaudeTokenPath())
}

// SavedClaudeToken is the saved token whatever the file's mode, "" when there is none: it is what the gate keeps off GitHub.
func SavedClaudeToken() (string, error) {
	b, err := os.ReadFile(ClaudeTokenPath())
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", errors.New("the claude token file cannot be read, so the change cannot be checked for it")
	}
	scrub.Add(strings.TrimSpace(string(b)))
	return strings.TrimSpace(string(b)), nil
}

// ClaudeToken reads the saved token. A file that others could read is refused.
func ClaudeToken() (string, error) {
	p := ClaudeTokenPath()
	no := func(why string) (string, error) { return "", fmt.Errorf("%w: %s", core.ErrNotSignedIn, why) }
	fi, err := os.Lstat(p)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return no("there is no claude token; run `claude setup-token`, then `hexaship init --claude-token-file -` and paste it")
	case err != nil:
		return no("the claude token file " + p + " cannot be looked at")
	case !fi.Mode().IsRegular():
		return no(p + " is not a plain file")
	case fi.Mode().Perm()&0o077 != 0:
		return no(fmt.Sprintf("others on this computer can reach %s (mode %04o); run `chmod 600 %s`", p, fi.Mode().Perm(), p))
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return no("the claude token file " + p + " cannot be read")
	}
	t, err := parseToken(b)
	if err != nil {
		return no(p + ": " + err.Error())
	}
	scrub.Add(t)
	return t, nil
}
