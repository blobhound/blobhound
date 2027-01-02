//go:build !unix

package main

import (
	"errors"
	"os"
)

const supportsMCPUploads = false

func openRegularFile(*os.Root, string, os.FileInfo) (*os.File, error) {
	return nil, errors.New("MCP uploads require a supported Unix host")
}

func ownsPassfile(os.FileInfo) bool { return false }
