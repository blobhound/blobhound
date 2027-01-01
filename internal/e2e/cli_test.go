package e2e

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"blobhound/internal/client"
	"blobhound/internal/testapi"
	"github.com/google/go-cmp/cmp"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Exercise the installed binary over actual stdio, with the same encrypted
// file identity and storage as the CLI round trip.
func checkMCP(t *testing.T, first client.Item, original []byte) {
	t.Helper()
	host := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, &mcp.ClientOptions{
		ElicitationHandler: func(_ context.Context, q *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			if !strings.Contains(q.Params.Message, "roundtrip.txt") {
				return &mcp.ElicitResult{Action: "decline"}, nil
			}
			return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"delete": true}}, nil
		},
	})
	work := t.TempDir()
	cmd := exec.CommandContext(t.Context(), "./blobhound", "mcp", "--workspace", work) // #nosec G204 -- fixed local executable and test-owned workspace
	session, err := host.Connect(t.Context(), &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := session.Close(); err != nil {
			t.Error(err)
		}
	}()
	r, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "list", Arguments: map[string]int{"limit": 1}})
	if err != nil || r.IsError {
		t.Fatalf("MCP list failed: %+v, %v", r, err)
	}
	size := json.Number(strconv.FormatInt(first.Size, 10))
	want := map[string]any{
		"items": []any{map[string]any{"id": first.ID, "name": first.Name, "size": size}},
		"next":  first.ID,
	}
	if diff := cmp.Diff(want, r.StructuredContent); diff != "" {
		t.Fatalf("MCP list (-want +got)\n%s", diff)
	}
	call := func(name string, args map[string]any) string {
		t.Helper()
		res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil || res.IsError || len(res.Content) != 1 {
			t.Fatalf("MCP %s failed: %+v, %v", name, res, err)
		}
		return res.Content[0].(*mcp.TextContent).Text
	}
	if err := os.WriteFile(filepath.Join(work, "roundtrip.txt"), original, 0600); err != nil {
		t.Fatal(err)
	}
	var saved client.Item
	if err := json.Unmarshal([]byte(call("put", map[string]any{"path": "roundtrip.txt"})), &saved); err != nil || saved.ID == "" {
		t.Fatalf("upload: %v", err)
	}
	call("get", map[string]any{"id": saved.ID, "path": "copy.txt"})
	got, err := os.ReadFile(filepath.Join(work, "copy.txt")) // #nosec G304 -- test workspace
	if err != nil || !bytes.Equal(got, original) {
		t.Fatal("MCP download differs from upload")
	}
	call("delete", map[string]any{"id": saved.ID})
}

// TestCLIRoundTrip uses the built CLI and a temporary API fixture across processes.
func TestCLIRoundTrip(t *testing.T) {
	if os.Getenv("BLOBHOUND_RUN_E2E") != "1" {
		t.Skip("run make demo for the cross-process test")
	}
	base := testapi.NewHosted(t)
	t.Setenv("BLOBHOUND_URL", base)
	t.Setenv("BLOBHOUND_ALLOW_LOOPBACK_HTTP", "1")
	testCommands(t)
}

func TestExternalCLI(t *testing.T) {
	if os.Getenv("BLOBHOUND_RUN_INTEGRATION") != "1" {
		t.Skip("run make integration with dedicated test endpoints")
	}
	// A direct go test invocation must never fall back to the CLI's live defaults.
	api := os.Getenv("BLOBHOUND_TEST_URL")
	if api == "" {
		t.Fatal("set BLOBHOUND_TEST_URL to dedicated test endpoints")
	}
	t.Setenv("BLOBHOUND_URL", api)
	t.Setenv("BLOBHOUND_ALLOW_LOOPBACK_HTTP", "")
	testCommands(t)
}

func testCommands(t *testing.T) {
	t.Setenv("DO_NOT_TRACK", "1")
	t.Setenv("BLOBHOUND_STORAGE", "hosted")
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("BLOBHOUND_IDENTITY_MODE", "file")
	pass := filepath.Join(t.TempDir(), "pass")
	password := []byte(rand.Text())
	var bundle []byte
	if os.Getenv("BLOBHOUND_TEST_INBOX") == "" {
		bundle, password = testapi.TestBundle(t)
	}
	if err := os.WriteFile(pass, password, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BLOBHOUND_PASSPHRASE_FILE", pass)
	cli := func(input []byte, args ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "./blobhound", args...) // #nosec G204 -- local CLI built by Make, fixed subcommands
		cmd.Stdin = bytes.NewReader(input)
		cmd.Stderr = os.Stderr
		output, err := cmd.Output()
		if err != nil {
			t.Fatalf("%s failed: %v", args[0], err)
		}
		return output
	}

	t.Setenv("BLOBHOUND_IDENTITY", filepath.Join(t.TempDir(), "writer"))
	if bundle != nil {
		cli(bundle, "recover")
	} else {
		cli(nil, "init")
		email := testapi.TestAddress()
		cli([]byte(email), "verify", "--request-only")
		denied := exec.CommandContext(t.Context(), "./blobhound", "list")
		out, err := denied.CombinedOutput()
		if err == nil || !bytes.Contains(out, []byte("blobhound verify")) {
			t.Fatal("list did not require verification")
		}
		cli(testapi.TestCode(t, email), "verify", "--code-only")
	}
	original := []byte("expense,usd\r\nAirfare,425\r\nLodging,315\r\nTaxi,60\r\n")
	var uploaded []client.Item
	for _, report := range []struct {
		project, period, issued string
		data                    []byte
	}{
		{"Atlas", "2026-Q3", "2026-10-04", original},
		{"Atlas", "2026-Q2", "2026-07-02", bytes.ReplaceAll(original, []byte("425"), []byte("190"))},
		{"Borealis", "2026-Q3", "2026-10-06", bytes.ReplaceAll(original, []byte("315"), []byte("620"))},
	} {
		out := cli(report.data, "put", "--name", "expenses.csv", "--project", report.project,
			"--period", report.period, "--file-date", report.issued, "--kind", "report",
			"--description", "Reimbursements for airfare and lodging", "-")
		var item client.Item
		if err := json.Unmarshal(out, &item); err != nil {
			t.Fatal(err)
		}
		defer cli(nil, "delete", item.ID)
		uploaded = append(uploaded, item)
	}
	code := cli(nil, "export")
	defer clear(code)
	t.Setenv("BLOBHOUND_IDENTITY", filepath.Join(t.TempDir(), "reader"))
	cli(code, "recover")

	slices.SortFunc(uploaded, func(a, b client.Item) int { return strings.Compare(a.ID, b.ID) })
	var first, last client.Results
	if err := json.Unmarshal(cli(nil, "list", "--limit", "2"), &first); err != nil || first.Next != uploaded[1].ID {
		t.Fatalf("expected a cursor after the second object: %v", err)
	}
	if err := json.Unmarshal(cli(nil, "list", "--limit", "2", "--after", first.Next), &last); err != nil || last.Next != "" {
		t.Fatalf("expected the last page: %v", err)
	}
	if diff := cmp.Diff(uploaded, slices.Concat(first.Items, last.Items)); diff != "" {
		t.Fatalf("listed records (-want +got)\n%s", diff)
	}
	checkMCP(t, uploaded[0], original)
	var inspected client.Item
	if err := json.Unmarshal(cli(nil, "inspect", first.Next), &inspected); err != nil || !cmp.Equal(uploaded[1], inspected) {
		t.Fatalf("inspected record differs from upload: %v", err)
	}

	search := func(args ...string) []client.Item {
		t.Helper()
		var hits client.Results
		if err := json.Unmarshal(cli(nil, append([]string{"search", "flights hotels"}, args...)...), &hits); err != nil {
			t.Fatal(err)
		}
		return hits.Items
	}
	if hits := search(); len(hits) != 3 {
		t.Fatalf("expected three candidates, got %d", len(hits))
	}
	hits := search("--project", "Atlas", "--period", "2026-Q3")
	if len(hits) != 1 || hits[0].Encryption != "age-mlkem768x25519" || hits[0].Score == nil || *hits[0].Score <= 0 {
		t.Fatal("expected one matching hybrid age report")
	}
	retrieved := cli(nil, "get", hits[0].ID)
	if !bytes.Equal(retrieved, original) {
		t.Fatal("retrieved bytes differ from the original")
	}
	// A second agent saves an edit using the exact version it opened.
	edited := bytes.ReplaceAll(original, []byte("425"), []byte("450"))
	var next client.Item
	if err := json.Unmarshal(cli(edited, "put", "--update", hits[0].ID, "-"), &next); err != nil {
		t.Fatal(err)
	}
	defer cli(nil, "delete", next.ID)
	if next.Version != 2 || next.FileID != hits[0].ID || !cmp.Equal(next.Metadata, hits[0].Metadata) {
		t.Fatal("edit lost the file's identity or metadata")
	}
	if current := search("--project", "Atlas", "--period", "2026-Q3"); len(current) != 1 || current[0].ID != next.ID {
		t.Fatal("expected only the updated report after sync")
	}
	var history client.Results
	if err := json.Unmarshal(cli(nil, "versions", next.FileID), &history); err != nil || len(history.Items) != 2 ||
		history.Items[0].ID != next.ID || history.Items[1].ID != hits[0].ID {
		t.Fatal("missing version history", err)
	}
	if !bytes.Equal(cli(nil, "get", next.ID), edited) || !bytes.Equal(cli(nil, "get", hits[0].ID), original) {
		t.Fatal("could not retrieve both report versions")
	}
}
