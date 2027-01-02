//go:build unix

package main

import (
	"os"
	"syscall"
)

const supportsMCPUploads = true

func openRegularFile(dir *os.Root, base string, before os.FileInfo) (*os.File, error) {
	// A FIFO substituted after Lstat must not hang the server, and hard links
	// to files outside the workspace must not grant read access.
	f, err := dir.OpenFile(base, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !os.SameFile(before, st) || st.Sys().(*syscall.Stat_t).Nlink != 1 {
		_ = f.Close()
		return nil, errWorkspace
	}
	return f, nil
}

func ownsPassfile(st os.FileInfo) bool {
	return int(st.Sys().(*syscall.Stat_t).Uid) == os.Getuid()
}
