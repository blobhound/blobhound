package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/spf13/cobra"
)

// The installer must work with native agent binaries, even without Node.
// Inspect configuration offline: asking a host for server status can run it.
func mcpRegistrationCommand() *cobra.Command {
	var previous bool
	cmd := &cobra.Command{
		Use:    "mcp-registration HOST",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			identity, err := identityPath()
			if err != nil {
				return err
			}
			return inspectRegistration(cmd.InOrStdin(), cmd.OutOrStdout(), args[0], identity, clientConfig().S3 != nil, previous)
		},
	}
	cmd.Flags().BoolVar(&previous, "previous", false, "Save a recognized Claude Code entry for rollback")
	return cmd
}

var errRegistration = errors.New("cannot read MCP registration")
var installerPassfile = regexp.MustCompile(`^passphrase\.[A-Za-z0-9]{8}$`)

type registrationTransport struct {
	Type    string            `json:"type"`
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env"`
	EnvVars []string          `json:"env_vars"`
	Cwd     string            `json:"cwd"`
}

func inspectRegistration(r io.Reader, w io.Writer, host, identity string, s3, previous bool) error {
	const maxConfig = 16 << 20
	data, err := io.ReadAll(io.LimitReader(r, maxConfig+1))
	if err != nil || len(data) > maxConfig {
		return errRegistration
	}
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	var doc map[string]json.RawMessage
	if json.Unmarshal(data, &doc) != nil || doc == nil {
		return errRegistration
	}
	var entry json.RawMessage
	switch host {
	case "pi", "claude":
		var servers map[string]json.RawMessage
		if raw, ok := doc["mcpServers"]; ok && (json.Unmarshal(raw, &servers) != nil || servers == nil) {
			return errRegistration
		}
		entry = servers["blobhound"]
	case "codex":
		entry = data
	default:
		return errRegistration
	}
	mode := "absent"
	if entry != nil {
		mode = registrationMode(host, entry, identity, s3)
	}
	if previous {
		// Only this entry may be passed back to Claude if an approved upgrade
		// fails. Never echo the rest of the profile or an unknown environment.
		if host != "claude" || mode == "absent" || mode == "existing" {
			return errRegistration
		}
		_, err = w.Write(entry)
		return err
	}
	_, err = fmt.Fprint(w, mode)
	return err
}

func registrationMode(host string, entry json.RawMessage, identity string, s3 bool) string {
	var t registrationTransport
	switch host {
	case "claude":
		// Never replace a custom entry or discard unrecognized options.
		var fields map[string]json.RawMessage
		if json.Unmarshal(entry, &fields) != nil || json.Unmarshal(entry, &t) != nil {
			return "existing"
		}
		for k := range fields {
			switch k {
			case "type", "command", "args", "env":
			default:
				return "existing"
			}
		}
	default:
		var settings struct {
			registrationTransport
			Enabled       *bool                 `json:"enabled"`
			DisabledTools []string              `json:"disabled_tools"`
			EnabledTools  []string              `json:"enabled_tools"`
			ToolExposure  json.RawMessage       `json:"toolExposure"`
			Exposure      string                `json:"exposure"`
			Transport     registrationTransport `json:"transport"`
		}
		if json.Unmarshal(entry, &settings) != nil || (settings.Enabled != nil && !*settings.Enabled) ||
			len(settings.DisabledTools) != 0 || settings.EnabledTools != nil || settings.ToolExposure != nil ||
			!slices.Contains([]string{"", "direct", "codemode"}, settings.Exposure) {
			return "existing"
		}
		t = settings.registrationTransport
		if host == "codex" {
			t = settings.Transport
		}
	}
	home := os.Getenv("HOME")
	if (t.Type != "" && t.Type != "stdio") || t.Cwd != "" || len(t.EnvVars) > 0 ||
		t.Command != filepath.Join(home, ".local/share/blobhound/scripts/blobhound") {
		return "existing"
	}
	mode := "workspace"
	switch {
	case slices.Equal(t.Args, []string{"mcp"}):
		mode = "legacy"
	case !slices.Equal(t.Args, []string{"mcp", "--workspace", "."}):
		return "existing"
	}
	for k := range t.Env {
		switch k {
		case "DBUS_SESSION_BUS_ADDRESS", "XDG_CONFIG_HOME", "BLOBHOUND_IDENTITY", "BLOBHOUND_PASSPHRASE_FILE", "BLOBHOUND_STORAGE":
		default:
			return "existing"
		}
	}
	config := cmp.Or(t.Env["XDG_CONFIG_HOME"], filepath.Join(home, ".config"))
	if runtime.GOOS == "darwin" {
		config = filepath.Join(home, "Library/Application Support")
	}
	id := cmp.Or(t.Env["BLOBHOUND_IDENTITY"], filepath.Join(config, "blobhound/identity"))
	backend := t.Env["BLOBHOUND_STORAGE"]
	want := "hosted"
	if s3 {
		want = "s3"
	}
	if !filepath.IsAbs(id) || filepath.Clean(id) != filepath.Clean(identity) || (backend != "" && backend != want) {
		return "existing"
	}
	if mode == "workspace" && s3 && backend == "" {
		mode = "storage"
	}
	file := t.Env["BLOBHOUND_PASSPHRASE_FILE"]
	if file == "" {
		return mode
	}
	if filepath.Clean(file) != file || filepath.Dir(file) != filepath.Join(home, ".local/state/blobhound") ||
		!installerPassfile.MatchString(filepath.Base(file)) || strings.ContainsAny(file, "\r\n|") {
		return "existing"
	}
	st, err := os.Lstat(file) // #nosec G703 -- inspect only a named installer file, never its contents
	if errors.Is(err, os.ErrNotExist) {
		return mode
	}
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || !ownsPassfile(st) {
		return "existing"
	}
	return mode + "|" + file
}
