package main

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"

	"blobhound/internal/api"
)

var errWorkspace = errors.New("use a workspace-relative file path without hidden entries, links or traversal")

// Pin the destination directory for the duration of a transfer. A client can
// never select a different root in a tool call. os.Root confines resolution
// even if a path component changes between checks.
func (f *fileTools) parent(name string) (*os.Root, string, error) {
	if !fs.ValidPath(name) || !filepath.IsLocal(name) || strings.Contains(name, "\\") ||
		name == "-" || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return nil, "", errWorkspace
	}
	current, err := f.root.Stat(".")
	if err != nil {
		return nil, "", err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, "", err
	}
	for _, broad := range []string{home, string(os.PathSeparator)} {
		if st, err := os.Stat(broad); err == nil && os.SameFile(current, st) {
			return nil, "", errors.New("start the agent in a project folder to transfer files")
		}
	}
	dir, base := path.Split(name)
	prefix := ""
	for part := range strings.SplitSeq(name, "/") {
		if strings.HasPrefix(part, ".") {
			return nil, "", errWorkspace
		}
		prefix += part
		if prefix == name {
			break
		}
		st, err := f.root.Lstat(prefix)
		if err != nil || !st.IsDir() {
			return nil, "", errWorkspace
		}
		prefix += "/"
	}
	parent, err := f.root.OpenRoot(path.Clean(dir))
	if err != nil {
		return nil, "", errWorkspace
	}
	return parent, base, nil
}

func (f *fileTools) openSource(name string) (*os.File, error) {
	dir, base, err := f.parent(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = dir.Close() }()
	info, err := dir.Lstat(base)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errWorkspace
	}
	if info.Size() > api.MaxUpload {
		return nil, errors.New("file exceeds the 16 MiB upload limit")
	}
	// A custom identity or passphrase path could be inside the project.
	identity, err := identityPath()
	if err != nil {
		return nil, err
	}
	for _, secret := range []string{identity, os.Getenv("BLOBHOUND_PASSPHRASE_FILE")} {
		if secret != "" {
			if st, err := os.Stat(secret); err == nil && os.SameFile(info, st) { // #nosec G703 -- operator-configured paths, compare metadata only
				return nil, errWorkspace
			}
		}
	}
	return openRegularFile(dir, base, info)
}
