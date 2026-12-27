package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"blobhound/internal/client"
	"blobhound/internal/testapi"
	"github.com/zalando/go-keyring"
)

func TestDiagnosticRedactsSecrets(t *testing.T) {
	for _, err := range []error{
		&os.PathError{Op: "open", Path: "private-filename", Err: os.ErrNotExist},
		&url.Error{Op: "Put", URL: "https://example.com/?private-token", Err: errors.New("private")},
		errors.New("unknown command private-value"),
	} {
		if strings.Contains(diagnostic(err), "private") {
			t.Error("sensitive data in error log")
		}
	}
}

func TestClientConfig(t *testing.T) {
	const api = "https://api.example.test"
	t.Setenv("BLOBHOUND_URL", "")
	if clientConfig().API != defaultAPIURL {
		t.Fatal("wrong default API")
	}
	t.Setenv("BLOBHOUND_URL", api)
	if clientConfig().API != api {
		t.Fatal("API override ignored")
	}
}

func cliOutput(t *testing.T, args ...string) string {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := f.Close(); err != nil {
			t.Error(err)
		}
	}()
	old := os.Stdout
	os.Stdout = f
	defer func() { os.Stdout = old }()
	if err := run(t.Context(), args); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestCLI(t *testing.T) {
	t.Setenv("DO_NOT_TRACK", "1")
	t.Setenv("BLOBHOUND_STORAGE", "hosted")
	keyring.MockInit()
	t.Cleanup(keyring.MockRestore)
	t.Setenv("BLOBHOUND_IDENTITY_MODE", "keyring")
	dir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", dir)
	t.Setenv("HOME", dir)
	t.Setenv("BLOBHOUND_URL", "https://api.example.test/v2")
	t.Setenv("BLOBHOUND_STORAGE_URL", "")
	t.Setenv("BLOBHOUND_IDENTITY", filepath.Join(dir, "identity"))
	call := func(args ...string) string { return cliOutput(t, args...) }
	if strings.Contains(call("help"), "blobhound serve") || run(t.Context(), []string{"serve", "--help"}) == nil {
		t.Error("unexpected server subcommand")
	}
	if got := call("limits"); got != "16 MiB per file\n5 GiB total per user\n" {
		t.Errorf("unexpected hosted storage limits: %q", got)
	}
	call("init")
	if err := run(t.Context(), []string{"list"}); err == nil || !strings.Contains(err.Error(), "BLOBHOUND_URL") {
		t.Fatal("invalid API override did not fail closed")
	}
	base := testapi.New(t)
	t.Setenv("BLOBHOUND_URL", base)
	t.Setenv("BLOBHOUND_ALLOW_LOOPBACK_HTTP", "1")
	source := filepath.Join(dir, "private.bin")
	data := []byte{0, 1, 2, 3, 255}
	if err := os.WriteFile(source, data, 0600); err != nil {
		t.Fatal(err)
	}
	var put client.Item
	if err := json.Unmarshal([]byte(call("put", source, "--project", "Atlas", "--tag", "private")), &put); err != nil || put.Encryption != "age-mlkem768x25519" || put.Size != int64(len(data)) {
		t.Fatalf("unexpected upload: %+v %v", put, err)
	}
	for _, cmd := range [][]string{{"list"}, {"inspect", put.ID}, {"search", "--project", "Atlas", "--tag", "private"}} {
		output := call(cmd...)
		if !strings.Contains(output, put.ID) || strings.Contains(output, `"key":`) || strings.Contains(output, `"embedding":`) {
			t.Fatalf("unexpected %s output", cmd[0])
		}
	}
	if !strings.Contains(call("search", "--keyword-only", "private"), put.ID) {
		t.Fatal("expected keyword match")
	}
	if call("get", put.ID) != string(data) {
		t.Fatal("stdout bytes differ")
	}
	output := filepath.Join(dir, "out")
	call("get", "--out", output, put.ID)
	got, err := os.ReadFile(output) // #nosec G304 -- test-owned directory
	if err != nil || !bytes.Equal(got, data) {
		t.Fatal("output file differs")
	}
	if err := run(t.Context(), []string{"get", "--out", output, put.ID}); err == nil {
		t.Fatal("overwrote output file")
	}
	call("delete", put.ID)
	if err := run(t.Context(), []string{"get", put.ID}); err == nil {
		t.Fatal("retrieved deleted object")
	}
}

func TestIdentityFileSafety(t *testing.T) {
	keyring.MockInit()
	t.Cleanup(keyring.MockRestore)
	t.Setenv("BLOBHOUND_IDENTITY_MODE", "keyring")
	dir := t.TempDir()
	path := filepath.Join(dir, "private", "secret")
	t.Setenv("BLOBHOUND_IDENTITY", path)
	if err := identityCommand(t.Context(), "init"); err != nil {
		t.Fatal(err)
	}
	id, err := loadIdentity(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bounded(strings.NewReader(strings.Repeat(" ", 4097))); err == nil {
		t.Error("silently truncated recovery input")
	}
	if err := identityCommand(t.Context(), "init"); err == nil {
		t.Fatal("overwrote existing identity")
	}
	again, err := loadIdentity(t.Context())
	if err != nil || again.Owner() != id.Owner() {
		t.Fatal("identity changed")
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm()&0077 != 0 {
			t.Fatal("unsafe identity file mode")
		}
		if err := os.Chmod(path, 0644); err != nil { // #nosec G302 -- deliberately insecure permissions in negative test
			t.Fatal(err)
		}
		if _, err := loadIdentity(t.Context()); err == nil {
			t.Fatal("read world-readable identity")
		}
		if err := os.Chmod(path, 0600); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(dir, "link")
		if err := os.Symlink(path, link); err != nil {
			t.Fatal(err)
		}
		t.Setenv("BLOBHOUND_IDENTITY", link)
		if _, err := loadIdentity(t.Context()); err == nil {
			t.Fatal("read symlinked identity")
		}
	}
}

func TestInvalidRecoveryCreatesNothing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "identity")
	t.Setenv("BLOBHOUND_IDENTITY", path)
	t.Setenv("BLOBHOUND_IDENTITY_MODE", "file")
	pass := filepath.Join(dir, "pass")
	if err := os.WriteFile(pass, []byte(rand.Text()), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BLOBHOUND_PASSPHRASE_FILE", pass)
	f, err := os.CreateTemp(dir, "bad")
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = f
	defer func() { os.Stdin = old; _ = f.Close() }()
	if err := run(t.Context(), []string{"recover"}); err == nil {
		t.Fatal("accepted invalid bundle")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("created identity after failed recovery")
	}
}

func TestNoKeyringFallback(t *testing.T) {
	keyring.MockInitWithError(errors.New("unavailable"))
	t.Cleanup(keyring.MockRestore)
	path := filepath.Join(t.TempDir(), "id")
	t.Setenv("BLOBHOUND_IDENTITY", path)
	t.Setenv("BLOBHOUND_IDENTITY_MODE", "")
	if err := identityCommand(t.Context(), "init"); err == nil {
		t.Fatal("silent keyring fallback")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("created fallback file")
	}
}
