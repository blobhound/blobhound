package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"blobhound/internal/testapi"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/zalando/go-keyring"
)

func TestMCPList(t *testing.T) {
	keyring.MockInit()
	t.Cleanup(keyring.MockRestore)
	dir := t.TempDir()
	path := filepath.Join(dir, "private-identity")
	t.Setenv("BLOBHOUND_IDENTITY", path)
	t.Setenv("BLOBHOUND_IDENTITY_MODE", "keyring")
	t.Setenv("BLOBHOUND_PASSPHRASE_FILE", "")
	t.Setenv("BLOBHOUND_STORAGE", "hosted")
	t.Setenv("BLOBHOUND_URL", testapi.New(t))
	t.Setenv("BLOBHOUND_ALLOW_LOOPBACK_HTTP", "1")
	t.Setenv("DO_NOT_TRACK", "1")

	// Hosts discover tools before users have set up an identity.
	ctx := t.Context()
	serverSide, clientSide := mcp.NewInMemoryTransports()
	server, err := newMCPServer("test").Connect(ctx, serverSide, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = server.Close() }()
	host := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := host.Connect(ctx, clientSide, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = session.Close() }()
	tools, err := session.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 1 || tools.Tools[0].Name != "list" ||
		tools.Tools[0].Annotations == nil || !tools.Tools[0].Annotations.ReadOnlyHint {
		t.Fatalf("expected only the read-only list tool, got %+v, %v", tools, err)
	}
	if _, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "export"}); err == nil {
		t.Fatal("unexpected access to key export")
	}
	call := func(args map[string]any, wantError string) string {
		t.Helper()
		r, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "list", Arguments: args})
		if err != nil || len(r.Content) != 1 {
			t.Fatalf("list call failed: %+v, %v", r, err)
		}
		text := r.Content[0].(*mcp.TextContent).Text
		if r.IsError != (wantError != "") || !strings.Contains(text, wantError) {
			t.Fatalf("list error %q expected, got %q", wantError, text)
		}
		if strings.Contains(text, "private-") {
			t.Fatalf("private value in result: %s", text)
		}
		return text
	}
	call(nil, "no identity")
	call(map[string]any{"after": "private-cursor"}, "invalid list cursor")
	call(map[string]any{"limit": 0}, "limit must be")
	call(map[string]any{"limit": 101}, "limit must be")
	call(map[string]any{"path": "private-file"}, "unexpected additional properties")
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("list created an identity")
	}

	cliOutput(t, "init")
	if got := call(nil, ""); got != `{"items":[]}` {
		t.Fatalf("unexpected empty page: %s", got)
	}
	for _, name := range []string{"one.txt", "two.txt"} {
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, []byte("private-bytes"), 0600); err != nil {
			t.Fatal(err)
		}
		cliOutput(t, "put", "--description", "private-description", "--tag", "private-tag", file)
	}
	var first, last listPage
	if err := json.Unmarshal([]byte(call(map[string]any{"limit": 1}, "")), &first); err != nil ||
		len(first.Items) != 1 || first.Next == "" || first.Next != first.Items[0].ID {
		t.Fatalf("invalid first page: %+v, %v", first, err)
	}
	if err := json.Unmarshal([]byte(call(map[string]any{"after": first.Next}, "")), &last); err != nil ||
		len(last.Items) != 1 || last.Next != "" || last.Items[0].ID <= first.Next || last.Items[0].Name == first.Items[0].Name {
		t.Fatalf("invalid last page: %+v, %v", last, err)
	}

	// A previously successful call must not leave an unlocked session behind.
	keyring.MockInitWithError(errors.New("private-keyring-error"))
	call(nil, "keyring")
	if err := os.WriteFile(path, []byte("age-encryption.org/v1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	call(nil, "noninteractive")
}
