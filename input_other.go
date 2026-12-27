//go:build !linux && !darwin && !dragonfly && !freebsd && !netbsd && !openbsd

package main

import (
	"context"
	"fmt"
	"os"

	"golang.org/x/term"
)

func (in commandInput) Read(p []byte) (int, error) {
	if err := in.ctx.Err(); err != nil {
		return 0, err
	}
	return in.file.Read(p)
}

func readHidden(_ context.Context, file *os.File, prompt string) ([]byte, error) {
	fmt.Fprint(os.Stderr, prompt)
	b, err := term.ReadPassword(int(file.Fd()))
	fmt.Fprintln(os.Stderr)
	return b, err
}
