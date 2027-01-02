package main

import (
	"errors"
	"io/fs"
	"os"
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
	if !filepath.IsAbs(home) {
		return nil, "", errWorkspace
	}
	for broad := filepath.Clean(home); ; broad = filepath.Dir(broad) {
		if st, err := os.Stat(broad); err == nil && os.SameFile(current, st) {
			return nil, "", errors.New("start the agent in a project folder to transfer files")
		}
		if filepath.Dir(broad) == broad {
			break
		}
	}
	if strings.HasPrefix(name, ".") || strings.Contains(name, "/.") {
		return nil, "", errWorkspace
	}
	parent, err := f.root.OpenRoot(".")
	if err != nil {
		return nil, "", errWorkspace
	}
	for {
		part, rest, more := strings.Cut(name, "/")
		if !more {
			return parent, part, nil
		}
		before, err := parent.Lstat(part)
		if err != nil || !before.IsDir() {
			_ = parent.Close()
			return nil, "", errWorkspace
		}
		next, err := openCheckedDirectory(parent, part, before)
		_ = parent.Close()
		if err != nil {
			return nil, "", err
		}
		parent, name = next, rest
	}
}

// OpenRoot can follow a relative symlink inside the root. Bind every
// component to the directory we inspected before resolving the next one.
func openCheckedDirectory(parent *os.Root, part string, before os.FileInfo) (*os.Root, error) {
	next, err := parent.OpenRoot(part)
	if err != nil {
		return nil, errWorkspace
	}
	opened, err := next.Stat(".")
	if err != nil || !os.SameFile(before, opened) {
		_ = next.Close()
		return nil, errWorkspace
	}
	return next, nil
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
