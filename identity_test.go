package main

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/iotest"

	"blobhound/internal/vault"
	"github.com/zalando/go-keyring"
)

func TestFileIdentityRecovery(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "first")
	pass := filepath.Join(dir, "pass")
	// Exercise a passphrase shorter than the old minimum across init, export and recovery.
	p := rand.Text()[:10]
	if err := os.WriteFile(pass, []byte(p+"\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BLOBHOUND_PASSPHRASE_FILE", pass)
	t.Setenv("BLOBHOUND_IDENTITY", path)
	t.Setenv("BLOBHOUND_IDENTITY_MODE", "file")
	if err := identityCommand(t.Context(), "init"); err != nil {
		t.Fatal(err)
	}
	data, err := privateFile(path)
	if err != nil || !bytes.HasPrefix(data, []byte("age-encryption.org/v1\n-> scrypt ")) || bytes.Contains(data, []byte(p)) {
		t.Fatal("expected private, encrypted identity")
	}
	id, err := vault.Recover(data, []byte(p))
	if err != nil {
		t.Fatal(err)
	}

	backup, err := os.CreateTemp(dir, "backup")
	if err != nil {
		t.Fatal(err)
	}
	in, out := os.Stdin, os.Stdout
	defer func() { os.Stdin, os.Stdout = in, out; _ = backup.Close() }()
	os.Stdout = backup
	if err := run(t.Context(), []string{"export"}); err != nil {
		t.Fatal(err)
	}
	os.Stdout = out
	if _, err := backup.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	os.Stdin = backup
	t.Setenv("BLOBHOUND_IDENTITY", filepath.Join(dir, "second"))
	if err := run(t.Context(), []string{"recover"}); err != nil {
		t.Fatal(err)
	}
	got, err := loadIdentity(t.Context())
	if err != nil || got.Owner() != id.Owner() {
		t.Fatal("recovered identity changed owner")
	}
}

func TestIdentityErrors(t *testing.T) {
	keyring.MockInit()
	t.Cleanup(keyring.MockRestore)
	dir := t.TempDir()
	path := filepath.Join(dir, "id")
	t.Setenv("BLOBHOUND_IDENTITY", path)
	t.Setenv("BLOBHOUND_PASSPHRASE_FILE", filepath.Join(dir, "missing"))
	if err := run(t.Context(), []string{"list"}); err == nil || !strings.Contains(err.Error(), "no identity") || !strings.HasSuffix(err.Error(), "https://blobhound.ai/guide#keys") {
		t.Fatal("expected missing identity error")
	}
	for _, mode := range []string{"unknown", "file"} {
		t.Setenv("BLOBHOUND_IDENTITY_MODE", mode)
		if err := identityCommand(t.Context(), "init"); err == nil {
			t.Fatal("created identity without valid settings")
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "empty"), []byte("\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BLOBHOUND_PASSPHRASE_FILE", filepath.Join(dir, "empty"))
	if err := identityCommand(t.Context(), "init"); err == nil {
		t.Fatal("accepted empty passphrase")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("left an identity on disk")
	}

	t.Setenv("BLOBHOUND_PASSPHRASE_FILE", dir)
	for _, data := range []string{"bh1_private-legacy-material", keyringPrefix + "bad", keyringPrefix + strings.Repeat("0", 32), "age-encryption.org/v1\n"} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if id, err := loadIdentity(t.Context()); id != nil || err == nil || strings.Contains(diagnostic(err), data) {
			t.Fatal("accepted or disclosed unusable identity")
		}
	}

	// A lost race creating the reference must not orphan a credential.
	t.Setenv("BLOBHOUND_IDENTITY_MODE", "keyring")
	id, err := vault.Generate()
	if err != nil {
		t.Fatal(err)
	}
	if err := storeIdentity(t.Context(), path, id, nil); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected exclusive create error, got %v", err)
	}
	if users, err := keyring.ListUsers(service); err != nil || len(users) != 0 {
		t.Fatal("left a credential behind")
	}
}

func TestMissingKeyringEntry(t *testing.T) {
	keyring.MockInit()
	t.Cleanup(keyring.MockRestore)
	path := filepath.Join(t.TempDir(), "identity")
	t.Setenv("BLOBHOUND_IDENTITY", path)
	ref := keyringPrefix + strings.Repeat("a", 32)
	if err := os.WriteFile(path, []byte(ref), 0600); err != nil {
		t.Fatal(err)
	}
	err := run(t.Context(), []string{"list"})
	if err == nil || !strings.Contains(diagnostic(err), "entry missing") || strings.Contains(diagnostic(err), "init") ||
		!strings.HasSuffix(diagnostic(err), "https://blobhound.ai/guide#keyring-access") {
		t.Fatalf("expected a missing keyring entry, got %v", err)
	}
}

func TestPassphraseConfirmation(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		confirm, mismatch, fail bool
	}{
		{"read once", false, false, false},
		{"confirm", true, false, false},
		{"mismatch", true, true, false},
		{"read error", true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first := []byte(rand.Text())
			second := bytes.Clone(first)
			if tc.mismatch {
				second[0] ^= 1
			}
			calls := 0
			got, err := promptPassphrase(tc.confirm, func(string) ([]byte, error) {
				calls++
				if tc.fail {
					return first, io.ErrUnexpectedEOF
				}
				if calls == 1 {
					return first, nil
				}
				return second, nil
			})
			if tc.fail || tc.mismatch {
				if err == nil || got != nil || !bytes.Equal(first, make([]byte, len(first))) {
					t.Fatal("failed read retained passphrase")
				}
			} else if err != nil || !bytes.Equal(got, first) {
				t.Fatal("passphrase read failed")
			}
			if tc.confirm && !tc.fail {
				if calls != 2 || !bytes.Equal(second, make([]byte, len(second))) {
					t.Fatal("confirmation missing or retained")
				}
			} else if calls != 1 {
				t.Fatal("unexpected confirmation")
			}
		})
	}
}

func TestDefaultIdentityPath(t *testing.T) {
	t.Setenv("BLOBHOUND_IDENTITY", "")
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("AppData", dir)
	base, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := identityPath(); err != nil || got != filepath.Join(base, "blobhound", "identity") {
		t.Fatalf("unexpected identity path %q: %v", got, err)
	}
	if runtime.GOOS == "linux" {
		t.Setenv("XDG_CONFIG_HOME", "relative")
		if _, err := loadIdentity(t.Context()); err == nil {
			t.Error("accepted relative config directory")
		}
		if err := identityCommand(t.Context(), "init"); err == nil {
			t.Error("created identity in a relative config directory")
		}
	}
}

func TestPartialOutputRemoved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out")
	r := io.MultiReader(strings.NewReader("partial"), iotest.ErrReader(io.ErrUnexpectedEOF))
	if err := writeNew(path, r); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("expected source error, got %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("left partial output")
	}
}
