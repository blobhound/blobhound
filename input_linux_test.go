package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"blobhound/internal/vault"
	"github.com/zalando/go-keyring"
	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

func testTerminal(t *testing.T) (*os.File, *os.File) {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = master.Close() })
	fd := int(master.Fd())
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	tty, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|unix.O_NOCTTY, 0) // #nosec G304 -- PTY number returned by the kernel
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tty.Close() })
	return master, tty
}

func TestInterruptAtPrompt(t *testing.T) {
	keyring.MockInit()
	t.Cleanup(keyring.MockRestore)
	t.Setenv("BLOBHOUND_STORAGE", "hosted")
	t.Setenv("BLOBHOUND_URL", "http://127.0.0.1:1")
	t.Setenv("BLOBHOUND_ALLOW_LOOPBACK_HTTP", "1")
	t.Setenv("BLOBHOUND_PASSPHRASE_FILE", "")
	t.Setenv("BLOBHOUND_IDENTITY_MODE", "keyring")
	path := filepath.Join(t.TempDir(), "identity")
	id, err := vault.Generate()
	if err != nil {
		t.Fatal(err)
	}
	if err := storeIdentity(t.Context(), path, id, nil); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BLOBHOUND_IDENTITY", path)
	for _, tc := range []struct {
		prompt string
		args   []string
		hidden bool
	}{
		{"Enter your email", []string{"verify"}, false},
		{"Enter your code", []string{"verify", "--code-only"}, true},
		{"Recovery passphrase", []string{"init"}, true},
	} {
		t.Run(tc.prompt, func(t *testing.T) {
			master, tty := testTerminal(t)
			in, stderr := os.Stdin, os.Stderr
			defer func() { os.Stdin, os.Stderr = in, stderr }()
			os.Stdin, os.Stderr = tty, tty
			if tc.args[0] == "init" {
				t.Setenv("BLOBHOUND_IDENTITY_MODE", "file")
				t.Setenv("BLOBHOUND_IDENTITY", filepath.Join(t.TempDir(), "new"))
			}
			fd := int(tty.Fd())
			before, err := term.GetState(fd)
			if err != nil {
				t.Fatal(err)
			}
			signals := make(chan os.Signal, 1)
			done := make(chan int, 1)
			go func() { done <- execute(tc.args, signals) }()
			// Wait for the prompt before interrupting the blocked read.
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			var output strings.Builder
			buf := make([]byte, 256)
			for !strings.Contains(output.String(), tc.prompt) {
				n, err := (commandInput{ctx, master}).Read(buf)
				if err != nil {
					t.Errorf("waiting for prompt: %v", err)
					break
				}
				output.Write(buf[:n])
			}
			mode, err := unix.IoctlGetTermios(fd, getTermios)
			if err != nil || (mode.Lflag&unix.ECHO == 0) != tc.hidden {
				t.Error("unexpected terminal echo mode")
			}
			signals <- os.Interrupt
			select {
			case status := <-done:
				if status != 130 {
					t.Fatalf("exit status %d", status)
				}
			case <-time.After(2 * time.Second):
				_, _ = master.Write([]byte{4})
				<-done
				t.Fatal("interrupt did not unblock input")
			}
			after, err := term.GetState(fd)
			if err != nil || *after != *before {
				t.Fatal("terminal state not restored")
			}
		})
	}
}

func TestInterruptPipe(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close(); _ = r.Close() }()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := (commandInput{ctx, r}).Read(make([]byte, 1)); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected read to stop on cancellation, got %v", err)
	}
	if _, err := readHidden(t.Context(), r, ""); err == nil {
		t.Fatal("allowed a hidden prompt without a terminal")
	}
	in := os.Stdin
	defer func() { os.Stdin = in }()
	os.Stdin = r
	t.Setenv("BLOBHOUND_IDENTITY", filepath.Join(t.TempDir(), "identity"))
	signals := make(chan os.Signal, 1)
	signals <- syscall.SIGTERM
	if status := execute([]string{"recover"}, signals); status != 143 {
		t.Fatalf("exit status %d", status)
	}
}

func TestInitTelemetryPrompt(t *testing.T) {
	for _, tc := range []struct {
		name, answer string
		enabled      bool
	}{
		{"yes", " YES \n", true},
		{"short", "y\n", true},
		{"no", "no\n", false},
		{"default", "\n", false},
		{"invalid", "maybe\n", false},
		{"eof", "\x04", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := isolateTelemetry(t)
			master, tty := testTerminal(t)
			stdin, stderr := os.Stdin, os.Stderr
			os.Stdin, os.Stderr = tty, tty
			defer func() { os.Stdin, os.Stderr = stdin, stderr }()
			if _, err := master.WriteString(tc.answer); err != nil {
				t.Fatal(err)
			}
			if !json.Valid([]byte(cliOutput(t, "init"))) {
				t.Fatal("prompt leaked into stdout")
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			buf := make([]byte, 1024)
			var prompt strings.Builder
			for !strings.Contains(prompt.String(), "[y/N]") {
				n, err := (commandInput{ctx, master}).Read(buf)
				if err != nil {
					t.Fatal(err)
				}
				prompt.Write(buf[:n])
			}
			if !strings.Contains(prompt.String(), "PostHog") {
				t.Fatal("missing telemetry disclosure")
			}
			if (cliOutput(t, "telemetry", "status") == "on\n") != tc.enabled {
				t.Error("wrong saved consent")
			}
			if tc.enabled {
				if len(tr.events) != 1 || tr.events[0]["properties"].(map[string]any)["command"] != "init" {
					t.Error("missing init event")
				}
			} else if len(tr.events) > 0 {
				t.Error("sent without consent")
			}
		})
	}
}
