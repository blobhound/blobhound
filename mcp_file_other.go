//go:build !unix

package main

import (
	"errors"
	"os"
)

func openRegularFile(*os.Root, string, os.FileInfo) (*os.File, error) {
	return nil, errors.New("MCP uploads require a supported Unix host")
}
