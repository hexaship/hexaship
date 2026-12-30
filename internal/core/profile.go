package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
)

// ProfileFile is the project's check settings, as a repo names them.
const ProfileFile = ".hexaship.json"

// A repo whose default branch has no ProfileFile keeps its settings in Home/profiles, outside every repo, working copy and box.
const maxProfile = 1 << 20

var repoPart = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// ProfileChoice is the one answer to where a repo's check settings come from.
type ProfileChoice struct {
	Raw     []byte // the settings in use; nil when there are none
	Local   string // the file on this computer in use; empty when the default branch's are in use, or none
	Ignored string // a file on this computer that the default branch's win over
}

// LocalProfileError is a file of check settings on this computer that cannot be used. It is never taken for a missing one.
type LocalProfileError struct{ Path, Why string }

func (e *LocalProfileError) Error() string {
	return "The check settings saved on this computer cannot be used (" + e.Path + ": " + e.Why + ")."
}

// LocalProfilePath is the file for remote ("owner/name"): a folder for each owner, so no two repos share one. GitHub ignores
// case in both names, so the path does too.
func LocalProfilePath(remote string) (string, error) { return repoFile("profiles", remote) }

// repoFile is remote's file in Home/dir.
func repoFile(dir, remote string) (string, error) {
	owner, name, ok := strings.Cut(strings.ToLower(remote), "/")
	for _, part := range []string{owner, name} {
		ok = ok && repoPart.MatchString(part) && part != "." && part != ".."
	}
	if !ok {
		return "", fmt.Errorf("%q is not a repo name", remote)
	}
	return filepath.Join(Home(), dir, owner, name+".json"), nil
}

func readLocalProfile(remote string) (raw []byte, path string, err error) {
	if path, err = LocalProfilePath(remote); err != nil {
		return nil, "", err
	}
	bad := func(why string) ([]byte, string, error) { return nil, path, &LocalProfileError{path, why} }
	// Never through a link, and what is looked at is what was opened. Not blocking: a pipe there must not hang a job.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, path, nil
	case errors.Is(err, syscall.ELOOP):
		return bad("it is a link")
	case err != nil:
		return bad(err.Error())
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return bad("it is not a plain file")
	}
	b, err := io.ReadAll(io.LimitReader(f, maxProfile+1))
	if err != nil {
		return bad(err.Error())
	}
	var p Profile
	if len(b) > maxProfile || json.Unmarshal(b, &p) != nil {
		return bad("it is not readable JSON check settings")
	}
	return append([]byte{}, b...), path, nil
}

// SaveLocalProfile keeps raw as remote's check settings on this computer. It never writes over a file that is there.
func SaveLocalProfile(remote string, raw []byte) (string, error) {
	path, err := LocalProfilePath(remote)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	_, werr := f.Write(raw)
	if err := errors.Join(werr, f.Close()); err != nil {
		return "", err
	}
	return path, nil
}

// ResolveProfile is the rule for where checks come from, used everywhere they are read: the default branch's ProfileFile
// (main, onMain true), else the file on this computer. Neither is ever the change being checked: callers read main from the
// default branch only, and the file is one no box can reach.
func ResolveProfile(remote string, main []byte, onMain bool) (ProfileChoice, error) {
	if onMain {
		c := ProfileChoice{Raw: append([]byte{}, main...)}
		if path, err := LocalProfilePath(remote); err == nil {
			if _, err := os.Lstat(path); err == nil {
				c.Ignored = path
			}
		}
		return c, nil
	}
	raw, path, err := readLocalProfile(remote)
	if err != nil || raw == nil {
		return ProfileChoice{}, err
	}
	return ProfileChoice{Raw: raw, Local: path}, nil
}

// LocalFingerprint names what this computer offers remote when its default branch has no ProfileFile, so that a result made
// with other settings can be told apart.
func LocalFingerprint(remote string) string {
	raw, _, err := readLocalProfile(remote)
	return Fingerprint(raw, err)
}

// Fingerprint is LocalFingerprint of settings already read, with the error reading them gave.
func Fingerprint(raw []byte, err error) string {
	switch {
	case err != nil:
		return "unreadable"
	case raw == nil:
		return "none"
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
