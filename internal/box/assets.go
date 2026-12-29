package box

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
)

// assetPath writes an embedded file to a per-user cache folder (0700), named by its content hash, and returns its path.
// Podman needs real files for seccomp= and CONTAINERS_CONF.
func assetPath(name string, content []byte) (string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		base = os.TempDir()
	}
	dir := filepath.Join(base, "hexaship", "box")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	sum := sha256.Sum256(content)
	path := filepath.Join(dir, hex.EncodeToString(sum[:6])+"-"+name)
	if b, err := os.ReadFile(path); err == nil && string(b) == string(content) {
		return path, nil
	}
	tmp, err := os.CreateTemp(dir, ".asset-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(content); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	return path, os.Rename(tmp.Name(), path)
}
