package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// This public ingestion token is shared with the website. CLI events never
// share an identifier with the browser, the vault, or even another event.
const posthogToken = "phc_sPVhG6N4eQtSEQsbwTJasYX9YtzitUC7GAWtb96hvW8d" // #nosec G101 -- public ingestion token, gitleaks:allow

func addTelemetry(root *cobra.Command) {
	dir, configErr := os.UserConfigDir()
	path := filepath.Join(dir, "blobhound", "telemetry")
	disabled := os.Getenv("DO_NOT_TRACK") == "1"
	root.AddCommand(&cobra.Command{
		Use: "telemetry [status|on|off]", Short: "Check or change optional CLI usage reporting to PostHog",
		ValidArgs: []string{"status", "on", "off"},
		Args:      cobra.MatchAll(cobra.MaximumNArgs(1), cobra.OnlyValidArgs),
		Long: `CLI telemetry is off by default. When enabled, successful commands share
the command name and CLI version with PostHog. No arguments, files, search
terms or identity are included. Run blobhound telemetry off to stop.
DO_NOT_TRACK=1 disables telemetry regardless of your saved preference.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if configErr != nil {
				return errors.New("cannot locate the user configuration directory")
			}
			if len(args) == 1 && args[0] != "status" {
				if disabled && args[0] == "on" {
					return errors.New("telemetry is disabled by DO_NOT_TRACK")
				}
				if err := saveTelemetry(path, args[0]); err != nil {
					return errors.New("cannot save the telemetry setting")
				}
			}
			enabled, _ := readTelemetry(path)
			state := "off"
			if enabled && !disabled {
				state = "on"
			}
			_, err := fmt.Fprintln(cmd.OutOrStdout(), state)
			return err
		},
	})

	// Cobra runs this hook only after a successful command. Never use the
	// original argument vector, command output or error text for analytics.
	root.PersistentPostRun = func(cmd *cobra.Command, _ []string) {
		if configErr != nil || disabled {
			return
		}
		switch cmd.Name() {
		case "init", "verify", "limits", "put", "get", "search", "list", "versions", "inspect", "delete":
		default:
			return
		}
		enabled, missing := readTelemetry(path)
		if cmd.Name() == "init" && missing {
			enabled = askTelemetry(cmd.Context(), path)
		}
		if enabled {
			captureCommand(cmd.Context(), cmd.Name(), root.Version)
		}
	}
}

// Only an explicit, privately stored opt-in enables reporting. The preference
// is local to this OS user and is never part of an identity backup.
func readTelemetry(path string) (enabled, missing bool) {
	data, err := privateFile(path)
	return err == nil && string(data) == "on\n", errors.Is(err, os.ErrNotExist)
}

func saveTelemetry(path, state string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".telemetry-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	_, err = f.WriteString(state + "\n")
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		return errors.Join(err, closeErr)
	}
	return os.Rename(f.Name(), path)
}

func askTelemetry(ctx context.Context, path string) bool {
	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stderr.Fd())) {
		return false
	}
	fmt.Fprint(os.Stderr, "Optional telemetry shares successful command names and the CLI version with PostHog.\nNo arguments, filenames, search terms or identity are included. Enable telemetry? [y/N] ")
	line, err := bufio.NewReader(commandInput{ctx, os.Stdin}).ReadSlice('\n')
	if err != nil || ctx.Err() != nil {
		return false
	}
	state := "off"
	switch strings.ToLower(strings.TrimSpace(string(line))) {
	case "y", "yes":
		state = "on"
	}
	if err := saveTelemetry(path, state); err != nil {
		fmt.Fprintln(os.Stderr, "Could not save your preference. Telemetry remains off.")
		return false
	}
	fmt.Fprintln(os.Stderr, "CLI telemetry is", state+". Change it with 'blobhound telemetry on' or 'blobhound telemetry off'.")
	return state == "on"
}

// Bound the delay on exit, never follow redirects, and keep failures
// silent so analytics cannot corrupt a file stream or fail a command.
var posthogClient = &http.Client{
	Timeout: 750 * time.Millisecond,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

func captureCommand(ctx context.Context, name, version string) {
	payload, err := json.Marshal(map[string]any{
		"api_key": posthogToken, "event": "cli_command", "distinct_id": rand.Text(),
		"properties": map[string]any{
			"command": name, "cli_version": version,
			"$process_person_profile": false, "$geoip_disable": true,
		},
	})
	if err != nil {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://us.i.posthog.com/i/v0/e/", bytes.NewReader(payload))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "")
	resp, err := posthogClient.Do(req)
	if err == nil {
		_ = resp.Body.Close()
	}
}
