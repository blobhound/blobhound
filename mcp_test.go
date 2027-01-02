package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"blobhound/internal/client"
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
	server, err := newMCPServer("test", nil).Connect(ctx, serverSide, nil)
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

func fileSession(t *testing.T, workspace string, options *mcp.ClientOptions) *mcp.ClientSession {
	t.Helper()
	return fileSessionVersion(t, workspace, options, "")
}

func fileSessionVersion(t *testing.T, workspace string, options *mcp.ClientOptions, protocol string) *mcp.ClientSession {
	t.Helper()
	root, err := os.OpenRoot(workspace)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	serverSide, clientSide := mcp.NewInMemoryTransports()
	server, err := newMCPServer("test", root).Connect(t.Context(), serverSide, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	host := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, options)
	session, err := host.Connect(t.Context(), clientSide, &mcp.ClientSessionOptions{ProtocolVersion: protocol})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func TestMCPFiles(t *testing.T) {
	if !supportsMCPUploads {
		t.Skip("requires local uploads")
	}
	keyring.MockInit()
	t.Cleanup(keyring.MockRestore)
	dir := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("BLOBHOUND_IDENTITY", filepath.Join(dir, "identity"))
	t.Setenv("BLOBHOUND_IDENTITY_MODE", "keyring")
	t.Setenv("BLOBHOUND_STORAGE", "hosted")
	t.Setenv("BLOBHOUND_URL", testapi.New(t))
	t.Setenv("BLOBHOUND_ALLOW_LOOPBACK_HTTP", "1")
	t.Setenv("DO_NOT_TRACK", "1")
	cliOutput(t, "init")
	secret := filepath.Join(dir, "private-secret")
	t.Setenv("BLOBHOUND_PASSPHRASE_FILE", secret)
	if err := os.Mkdir(filepath.Join(dir, "docs"), 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("private-secret", "private-passphrase")
	write("docs/one.txt", "private-bytes")
	write("second.txt", "new content")
	write(".env", "private-env")
	for _, link := range []struct{ name, target string }{
		{"outside", t.TempDir()}, {"inside", "docs"}, {"link", "docs/one.txt"},
	} {
		if err := os.Symlink(link.target, filepath.Join(dir, link.name)); err != nil {
			t.Fatal(err)
		}
	}
	external := filepath.Join(t.TempDir(), "external")
	if err := os.WriteFile(external, []byte("private-external"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(external, filepath.Join(dir, "alias")); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(filepath.Join(dir, "second.txt"), 16<<20+1); err != nil {
		t.Fatal(err)
	}
	var action, question string
	var approved bool
	session := fileSession(t, dir, &mcp.ClientOptions{ElicitationHandler: func(ctx context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
		question = req.Params.Message
		return &mcp.ElicitResult{Action: action, Content: map[string]any{"delete": approved}}, nil
	}})
	ctx := t.Context()
	tools, err := session.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 8 {
		t.Fatalf("tool discovery: %+v, %v", tools, err)
	}
	want := map[string]bool{"list": true, "search": true, "inspect": true, "versions": true, "get": false, "put": false, "update": false, "delete": false}
	for _, tool := range tools.Tools {
		readOnly, ok := want[tool.Name]
		if !ok || tool.Annotations == nil || tool.Annotations.ReadOnlyHint != readOnly {
			t.Fatalf("unexpected tool: %+v", tool)
		}
		delete(want, tool.Name)
	}
	call := func(name string, args map[string]any, wantError bool, out any) {
		t.Helper()
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil || len(result.Content) != 1 || result.IsError != wantError {
			t.Fatalf("%s: %+v, %v", name, result, err)
		}
		text := result.Content[0].(*mcp.TextContent).Text
		if strings.Contains(text, "private-") || strings.Contains(text, dir) {
			t.Fatal("exposed local path or secret")
		}
		if out != nil {
			if err := json.Unmarshal([]byte(text), out); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, name := range []string{"", "-", ".", "../file", "docs/../identity", dir, "docs", "link", "alias", "outside/one.txt", "inside/one.txt", "identity", "private-secret", ".env", "docs/.git/config", "second.txt", "missing", "missing/file", "a\\b", "ab\x00c"} {
		call("put", map[string]any{"path": name}, true, nil)
	}
	write("second.txt", "new content")
	var original, updated, inspected client.Item
	call("put", map[string]any{"path": "docs/one.txt", "project": "Atlas", "description": "Flight report", "tags": []string{"flight"}}, false, &original)
	if original.Name != "one.txt" || original.Version != 1 || original.ID == "" {
		t.Fatalf("put: %+v", original)
	}
	call("inspect", map[string]any{"id": original.ID}, false, &inspected)
	if inspected.Description != "Flight report" || inspected.Project != "Atlas" || inspected.ID != original.ID {
		t.Fatal("metadata mismatch")
	}
	var page client.Results
	call("search", map[string]any{"query": "flight", "project": "Atlas", "tags": []string{"flight"}, "keyword_only": true}, false, &page)
	if len(page.Items) != 1 || page.Items[0].ID != original.ID {
		t.Fatal("search did not find upload")
	}
	call("search", map[string]any{"project": "Other"}, false, &page)
	if len(page.Items) != 0 {
		t.Fatal("ignored filter")
	}
	call("search", map[string]any{}, true, nil)
	call("search", map[string]any{"query": "flight", "limit": 0}, true, nil)
	call("search", map[string]any{"query": "flight", "limit": 101}, true, nil)
	call("update", map[string]any{"path": "second.txt", "id": ""}, true, nil)
	call("update", map[string]any{"path": "second.txt", "id": original.ID}, false, &updated)
	if updated.Version != 2 || updated.PreviousID != original.ID || updated.Name != original.Name || updated.Project != "Atlas" {
		t.Fatal("did not preserve version history")
	}
	call("update", map[string]any{"path": "second.txt", "id": original.ID}, true, nil)
	call("versions", map[string]any{"id": original.ID, "limit": -1}, true, nil)
	call("versions", map[string]any{"id": original.ID, "after": "bad"}, true, nil)
	call("versions", map[string]any{"id": "invalid"}, true, nil)
	call("versions", map[string]any{"id": original.ID, "limit": 1}, false, &page)
	if len(page.Items) != 1 || page.Next != updated.ID || page.Items[0].ID != updated.ID {
		t.Fatal("first version page")
	}
	page = client.Results{}
	call("versions", map[string]any{"id": updated.ID, "after": updated.ID}, false, &page)
	if len(page.Items) != 1 || page.Next != "" || page.Items[0].ID != original.ID {
		t.Fatal("second version page")
	}
	call("versions", map[string]any{"id": updated.ID, "after": strings.Repeat("0", 32)}, true, nil)
	for _, name := range []string{"../escape", "outside/escape", "docs/one.txt", "link", "missing/one.txt", "-", ".git/config"} {
		call("get", map[string]any{"path": name, "id": original.ID}, true, nil)
	}
	var got getArgs
	call("get", map[string]any{"id": "", "path": "failed.txt"}, true, nil)
	call("get", map[string]any{"id": strings.Repeat("0", 32), "path": "failed.txt"}, true, nil)
	if _, err := os.Stat(filepath.Join(dir, "failed.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("failed download left output")
	}
	call("get", map[string]any{"id": original.ID, "path": "docs/copy.txt"}, false, &got)
	if got.Path != "docs/copy.txt" || got.ID != original.ID {
		t.Fatal("unexpected destination")
	}
	call("get", map[string]any{"id": updated.ID, "path": got.Path}, true, nil)
	file := filepath.Join(dir, "docs/copy.txt")
	content, err := os.ReadFile(file) // #nosec G304 -- constant filename in the test workspace
	if err != nil || string(content) != "private-bytes" {
		t.Fatal("wrong download")
	}
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("insecure permissions")
	}

	del := map[string]any{"id": updated.ID}
	call("delete", map[string]any{"id": updated.ID, "confirm": true}, true, nil)
	if question != "" {
		t.Fatal("unexpected confirmation")
	}
	action = "decline"
	call("delete", del, true, nil)
	if !strings.Contains(question, updated.ID) || !strings.Contains(question, original.Name) {
		t.Fatalf("wrong confirmation: %q", question)
	}
	action = "accept"
	call("delete", del, true, nil)
	other := fileSession(t, dir, nil)
	if result, err := other.CallTool(ctx, &mcp.CallToolParams{Name: "delete", Arguments: del}); err != nil || !result.IsError {
		t.Fatal("deletion without confirmation support")
	}
	urlOnly := fileSession(t, dir, &mcp.ClientOptions{Capabilities: &mcp.ClientCapabilities{
		Elicitation: &mcp.ElicitationCapabilities{URL: &mcp.URLElicitationCapabilities{}},
	}})
	if r, err := urlOnly.CallTool(ctx, &mcp.CallToolParams{Name: "delete", Arguments: del}); err != nil || !r.IsError {
		t.Fatal("accepted URL-only confirmation")
	}
	call("inspect", del, false, nil)
	// Even a trusted client must present the challenge for this exact version.
	manual := fileSession(t, dir, &mcp.ClientOptions{
		MultiRoundTrip: &mcp.MultiRoundTripOptions{Disabled: true},
		ElicitationHandler: func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			return nil, errors.New("unexpected automatic confirmation")
		},
	})
	challenge, err := manual.CallTool(ctx, &mcp.CallToolParams{Name: "delete", Arguments: del})
	if err != nil || !challenge.NeedsInput() || len(challenge.InputRequests) != 1 {
		t.Fatalf("expected delete challenge: %+v, %v", challenge, err)
	}
	for key := range challenge.InputRequests {
		response := mcp.InputResponseMap{key: &mcp.ElicitResult{Action: "accept", Content: map[string]any{"delete": true}}}
		for _, id := range []string{original.ID, updated.ID} {
			r, err := manual.CallTool(ctx, &mcp.CallToolParams{
				Name: "delete", Arguments: map[string]string{"id": id}, InputResponses: response,
			})
			if err != nil || !r.IsError {
				t.Fatalf("accepted mismatched or replayed approval: %+v, %v", r, err)
			}
		}
	}
	approved = true
	var deleted deleteResult
	call("delete", del, false, &deleted)
	if deleted.Deleted != updated.ID {
		t.Fatal("wrong deletion")
	}
	call("inspect", del, true, nil)
	var remaining listPage
	call("list", nil, false, &remaining)
	if len(remaining.Items) != 1 || remaining.Items[0].ID != original.ID {
		t.Fatal("did not promote previous version")
	}
	// A successful response is also single use. Verify rejection happens
	// before unlocking by making the identity unavailable on the replay.
	params := &mcp.CallToolParams{Name: "delete", Arguments: map[string]string{"id": original.ID}}
	challenge, err = manual.CallTool(ctx, params)
	if err != nil || !challenge.NeedsInput() || len(challenge.InputRequests) != 1 {
		t.Fatalf("missing confirmation: %v", err)
	}
	for key := range challenge.InputRequests {
		params.InputResponses = mcp.InputResponseMap{key: &mcp.ElicitResult{Action: "accept", Content: map[string]any{"delete": true}}}
	}
	if r, err := manual.CallTool(ctx, params); err != nil || r.IsError || r.NeedsInput() {
		t.Fatalf("valid confirmation failed: %+v %v", r, err)
	}
	t.Setenv("BLOBHOUND_IDENTITY", filepath.Join(dir, "missing"))
	if r, err := manual.CallTool(ctx, params); err != nil || !r.IsError || r.Content[0].(*mcp.TextContent).Text != "deletion was not confirmed" {
		t.Fatalf("replay reached the identity or storage: %+v %v", r, err)
	}
}

func TestExpiredDeleteApproval(t *testing.T) {
	ss := new(mcp.ServerSession)
	f := fileTools{pending: deleteApproval{ss, "version", "request", time.Now().Add(-time.Second)}}
	req := &mcp.CallToolRequest{Session: ss, Params: &mcp.CallToolParamsRaw{InputResponses: mcp.InputResponseMap{
		"request": &mcp.ElicitResult{Action: "accept", Content: map[string]any{"delete": true}},
	}}}
	if f.consumeApproval(req, "version") || f.pending != (deleteApproval{}) {
		t.Fatal("expired approval was accepted or retained")
	}
}

func TestLegacyMCPDelete(t *testing.T) {
	keyring.MockInit()
	t.Cleanup(keyring.MockRestore)
	dir := t.TempDir()
	t.Setenv("BLOBHOUND_IDENTITY", filepath.Join(dir, "identity"))
	t.Setenv("BLOBHOUND_IDENTITY_MODE", "keyring")
	t.Setenv("BLOBHOUND_STORAGE", "hosted")
	t.Setenv("BLOBHOUND_URL", testapi.New(t))
	t.Setenv("BLOBHOUND_ALLOW_LOOPBACK_HTTP", "1")
	t.Setenv("DO_NOT_TRACK", "1")
	cliOutput(t, "init")
	file := filepath.Join(dir, "report.txt")
	if err := os.WriteFile(file, []byte("example"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, protocol := range []string{"2025-06-18", "2025-11-25"} {
		t.Run(protocol, func(t *testing.T) {
			var item client.Item
			if err := json.Unmarshal([]byte(cliOutput(t, "put", file)), &item); err != nil {
				t.Fatal(err)
			}
			var prompts int
			host := fileSessionVersion(t, dir, &mcp.ClientOptions{ElicitationHandler: func(_ context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
				if !strings.Contains(req.Params.Message, item.ID) {
					return nil, errors.New("unexpected version")
				}
				prompts++
				if prompts == 1 {
					return &mcp.ElicitResult{Action: "cancel"}, nil
				}
				return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"delete": true}}, nil
			}}, protocol)
			for _, reject := range []bool{true, false} {
				r, err := host.CallTool(t.Context(), &mcp.CallToolParams{Name: "delete", Arguments: map[string]string{"id": item.ID}})
				if err != nil || r.IsError != reject || r.NeedsInput() {
					t.Fatalf("delete: %+v %v", r, err)
				}
			}
			if prompts != 2 {
				t.Fatalf("got %d confirmation requests", prompts)
			}
		})
	}
}

func TestMCPWorkspaceBounds(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root, err := os.OpenRoot(home)
	if err != nil {
		t.Fatal(err)
	}
	f := &fileTools{root: root}
	if _, _, err := f.parent("file.txt"); err == nil {
		t.Fatal("allowed transfers from the home directory")
	}
	if err := root.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.parent("file.txt"); err == nil {
		t.Fatal("lost confinement after workspace close")
	}
	if err := run(t.Context(), []string{"mcp", "--workspace", filepath.Join(home, "missing")}); err == nil {
		t.Fatal("started with a missing workspace")
	}
}

func TestMCPDirectoryPinning(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", filepath.Join(dir, "home"))
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	f := fileTools{root: root}
	if err := root.Mkdir("home", 0700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.parent("upload.txt"); err == nil {
		t.Fatal("allowed ancestor of home directory")
	}
	t.Setenv("HOME", t.TempDir())
	if err := root.MkdirAll("visible/child", 0700); err != nil {
		t.Fatal(err)
	}
	if err := root.Mkdir(".hidden", 0700); err != nil {
		t.Fatal(err)
	}
	pinned, base, err := f.parent("visible/child/output.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pinned.Close() }()
	before, err := root.Lstat("visible")
	if err != nil {
		t.Fatal(err)
	}
	if err := root.Rename("visible", "original"); err != nil {
		t.Fatal(err)
	}
	if err := root.Symlink(".hidden", "visible"); err != nil {
		t.Fatal(err)
	}
	if opened, err := openCheckedDirectory(root, "visible", before); err == nil {
		_ = opened.Close()
		t.Fatal("replacement directory accepted")
	}
	if err := writeNewFile(pinned, base, strings.NewReader("test")); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Stat("original/child/output.txt"); err != nil {
		t.Fatal(err)
	}
}
