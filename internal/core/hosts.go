package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
)

// Hosts is what a person decided about the hosts one repo's builds asked for. It is kept in Home/hosts, outside every repo,
// working copy and box, so nothing a change carries can add to it.
type Hosts struct {
	// Allowed are the hosts Hexaship fetches files from for this repo, besides the package registries (package box).
	Allowed []string `json:"allowed,omitempty"`
	// Asked are the hosts the person has already been asked about.
	Asked []string `json:"asked,omitempty"`
}

const maxHosts = 1 << 20

// HostsPath is remote's ("owner/name") file of hosts.
func HostsPath(remote string) (string, error) { return repoFile("hosts", remote) }

// ReadHosts is what was decided for remote; empty when nothing was. A file that cannot be read is an error, never taken
// for an allowed host.
func ReadHosts(remote string) (Hosts, error) {
	var h Hosts
	path, err := HostsPath(remote)
	if err != nil {
		return h, err
	}
	bad := func(why string) (Hosts, error) {
		return Hosts{}, fmt.Errorf("the list of allowed hosts cannot be used (%s: %s); fix or delete it", path, why)
	}
	// As for check settings: never through a link, and not blocking on a pipe.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return h, nil
	case err != nil:
		return bad(err.Error())
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return bad("it is not a plain file")
	}
	b, err := io.ReadAll(io.LimitReader(f, maxHosts+1))
	if err != nil || len(b) > maxHosts || json.Unmarshal(b, &h) != nil {
		return bad("it is not readable")
	}
	return h, nil
}

// ChangeHosts changes what was decided for remote. Jobs run in their own processes, so the whole change is made under the
// settings lock: one that notes a question can never bring back a host taken away meanwhile.
func ChangeHosts(remote string, change func(*Hosts)) error {
	release, err := LockSettings()
	if err != nil {
		return err
	}
	defer release()
	h, err := ReadHosts(remote)
	if err != nil {
		return err
	}
	change(&h)
	slices.Sort(h.Allowed)
	slices.Sort(h.Asked)
	h.Allowed, h.Asked = slices.Compact(h.Allowed), slices.Compact(h.Asked)
	b, err := json.MarshalIndent(h, "", "  ")
	if err != nil {
		return err
	}
	path, err := HostsPath(remote)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".hosts-*") // readable by the person alone
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, werr := f.Write(append(b, '\n'))
	if err := errors.Join(werr, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
