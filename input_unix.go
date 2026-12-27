//go:build linux || darwin || dragonfly || freebsd || netbsd || openbsd

package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// A signal cancels the command context, but the kernel can restart a blocking
// read. Wait for input in short intervals so cancellation runs normal cleanup.
func (in commandInput) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	fd := int(in.file.Fd())
	if fd < 0 {
		return 0, os.ErrClosed
	}
	fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}} // #nosec G115 -- POSIX file descriptors are signed ints
	for {
		if err := in.ctx.Err(); err != nil {
			return 0, err
		}
		n, err := unix.Poll(fds, 100)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return 0, err
		}
		if n > 0 {
			return in.file.Read(p)
		}
	}
}

// Keep line editing and signal generation enabled. Disable echo before showing
// the prompt, then restore the exact terminal state even on cancellation.
func readHidden(ctx context.Context, file *os.File, prompt string) ([]byte, error) {
	fd := int(file.Fd())
	original, err := unix.IoctlGetTermios(fd, getTermios)
	if err != nil {
		return nil, err
	}
	hidden := *original
	hidden.Lflag &^= unix.ECHO
	hidden.Lflag |= unix.ICANON | unix.ISIG
	hidden.Iflag |= unix.ICRNL
	if err := unix.IoctlSetTermios(fd, setTermios, &hidden); err != nil {
		return nil, err
	}
	defer func() {
		_ = unix.IoctlSetTermios(fd, setTermios, original)
		if ctx.Err() == nil {
			fmt.Fprintln(os.Stderr)
		}
	}()
	fmt.Fprint(os.Stderr, prompt)
	line, err := bufio.NewReader(commandInput{ctx, file}).ReadSlice('\n')
	return bytes.TrimSuffix(line, []byte{'\n'}), err
}
