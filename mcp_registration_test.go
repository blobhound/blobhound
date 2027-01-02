package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMCPRegistration(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("BLOBHOUND_IDENTITY", "")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("BLOBHOUND_STORAGE", "hosted")
	id, err := identityPath()
	if err != nil {
		t.Fatal(err)
	}
	helper := filepath.Join(home, ".local/share/blobhound/scripts/blobhound")
	passdir := filepath.Join(home, ".local/state/blobhound")
	if err := os.MkdirAll(passdir, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(passdir, "passphrase.Abc12345")
	if err := os.WriteFile(file, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(passdir, "passphrase.12345678")
	if err := os.Symlink(file, other); err != nil {
		t.Fatal(err)
	}
	workspace := []string{"mcp", "--workspace", "."}
	for _, tc := range []struct {
		name, host, want string
		options          map[string]any
		s3               bool
	}{
		{"default", "claude", "workspace", nil, false},
		{"legacy", "claude", "legacy", map[string]any{"args": []string{"mcp"}}, false},
		{"other directory", "claude", "existing", map[string]any{"args": []string{"mcp", "--workspace", "/home"}}, false},
		{"custom", "claude", "existing", map[string]any{"alwaysLoad": true}, false},
		{"custom command", "claude", "existing", map[string]any{"command": "/custom"}, false},
		{"remote", "claude", "existing", map[string]any{"type": "http"}, false},
		{"unexpected env", "claude", "existing", map[string]any{"env": map[string]string{"TOKEN": "private"}}, false},
		{"other identity", "claude", "existing", map[string]any{"env": map[string]string{"BLOBHOUND_IDENTITY": "/elsewhere"}}, false},
		{"s3 upgrade", "claude", "storage", nil, true},
		{"s3 pinned", "claude", "workspace", map[string]any{"env": map[string]string{"BLOBHOUND_STORAGE": "s3"}}, true},
		{"other storage", "claude", "existing", map[string]any{"env": map[string]string{"BLOBHOUND_STORAGE": "s3"}}, false},
		{"custom passfile", "claude", "existing", map[string]any{"env": map[string]string{"BLOBHOUND_PASSPHRASE_FILE": "/other"}}, false},
		{"linked passfile", "claude", "existing", map[string]any{"env": map[string]string{"BLOBHOUND_PASSPHRASE_FILE": other}}, false},
		{"missing passfile", "claude", "workspace", map[string]any{"env": map[string]string{"BLOBHOUND_PASSPHRASE_FILE": filepath.Join(passdir, "passphrase.abcdefgh")}}, false},
		{"disabled", "pi", "existing", map[string]any{"enabled": false}, false},
		{"pi", "pi", "workspace", map[string]any{"exposure": "direct"}, false},
		{"restricted", "pi", "existing", map[string]any{"toolExposure": "custom"}, false},
		{"codex", "codex", "workspace", nil, false},
		{"forwarded environment", "codex", "existing", map[string]any{"env_vars": []string{"TOKEN"}}, false},
		{"claude passfile", "claude", "workspace|" + file, map[string]any{"env": map[string]string{"BLOBHOUND_PASSPHRASE_FILE": file}}, false},
		{"codex passfile", "codex", "workspace|" + file, map[string]any{"env": map[string]string{"BLOBHOUND_PASSPHRASE_FILE": file}}, false},
		{"pi passfile", "pi", "workspace|" + file, map[string]any{"env": map[string]string{"BLOBHOUND_PASSPHRASE_FILE": file}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entry := map[string]any{"command": helper, "type": "stdio", "args": workspace}
			for k, v := range tc.options {
				entry[k] = v
			}
			doc := map[string]any{"unrelated": "private", "mcpServers": map[string]any{"blobhound": entry}}
			if tc.host == "codex" {
				doc = map[string]any{"transport": entry, "enabled": true}
			}
			data, err := json.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			if err := inspectRegistration(bytes.NewReader(data), &out, tc.host, id, tc.s3, false); err != nil || out.String() != tc.want {
				t.Fatalf("got %q, %v, want %q", out.String(), err, tc.want)
			}
			out.Reset()
			err = inspectRegistration(bytes.NewReader(data), &out, tc.host, id, tc.s3, true)
			if tc.host != "claude" || tc.want == "existing" {
				if err == nil || out.Len() != 0 {
					t.Fatal("exported unrecognized settings")
				}
			} else if want, _ := json.Marshal(entry); err != nil || !bytes.Equal(want, out.Bytes()) {
				t.Fatalf("rollback should only contain the selected entry, got %q, %v", out.String(), err)
			}
		})
	}
	for _, input := range []string{"null", "{", `{"mcpServers":[]}`, `{"mcpServers":null}`} {
		var out bytes.Buffer
		if err := inspectRegistration(strings.NewReader(input), &out, "claude", id, false, false); err == nil || out.Len() != 0 {
			t.Fatal("accepted malformed profile")
		}
	}
	cmd := mcpRegistrationCommand()
	cmd.SetIn(strings.NewReader("\ufeff" + `{"projects":{"untrusted":{"mcpServers":{"blobhound":{}}}}}`))
	cmd.SetArgs([]string{"claude"})
	var out bytes.Buffer
	cmd.SetOut(&out)
	if err := cmd.Execute(); err != nil || out.String() != "absent" {
		t.Fatalf("project config affected user entry: %q, %v", out.String(), err)
	}
}
