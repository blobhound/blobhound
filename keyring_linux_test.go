package main

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/godbus/dbus/v5"
	"github.com/zalando/go-keyring"
)

func TestKeyringDiagnostics(t *testing.T) {
	t.Cleanup(keyring.MockRestore)
	dir := t.TempDir()
	path := filepath.Join(dir, "identity")
	t.Setenv("BLOBHOUND_IDENTITY", path)
	// Changing the creation mode must not bypass or replace existing keys.
	t.Setenv("BLOBHOUND_IDENTITY_MODE", "file")
	slot := strings.Repeat("b", 32)
	ref := keyringPrefix + slot
	if err := os.WriteFile(path, []byte(ref), 0600); err != nil {
		t.Fatal(err)
	}
	denied := &net.OpError{Op: "dial", Net: "unix", Addr: &net.UnixAddr{Name: "private"}, Err: os.NewSyscallError("connect", syscall.EPERM)}
	serviceError := func(name string) error {
		return dbus.Error{Name: name, Body: []any{"private " + slot}}
	}
	for _, tc := range []struct {
		cause error
		want  string
	}{
		{denied, "agent sandbox"},
		{syscall.EACCES, "access denied"},
		{serviceError("org.freedesktop.DBus.Error.AccessDenied"), "access denied"},
		{syscall.ENOENT, "D-Bus session"},
		{syscall.ECONNREFUSED, "D-Bus session"},
		{serviceError("org.freedesktop.DBus.Error.ServiceUnknown"), "Secret Service"},
		{serviceError("org.freedesktop.Secret.Error.IsLocked"), "keyring is locked"},
		{errors.New("private " + slot), "keyring unavailable"},
	} {
		keyring.MockInitWithError(tc.cause)
		err := run(t.Context(), []string{"put", filepath.Join(dir, "nonexistent")})
		if err == nil {
			t.Fatal("unexpected upload")
		}
		got := diagnostic(err)
		if !strings.HasSuffix(got, "https://blobhound.ai/guide#keyring-access") {
			t.Errorf("missing keyring guide in %q", got)
		}
		if !strings.Contains(got, tc.want) || strings.Contains(got, slot) || strings.Contains(got, "private") {
			t.Errorf("expected redacted %q error, got %q", tc.want, got)
		}
	}
	if data, err := privateFile(path); err != nil || string(data) != ref {
		t.Fatal("keyring failure changed the identity")
	}
}
