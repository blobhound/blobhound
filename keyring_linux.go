package main

import (
	"errors"
	"os"
	"os/exec"
	"syscall"

	"github.com/godbus/dbus/v5"
)

// Only expose known error categories. D-Bus messages can contain private
// object paths, account details or arbitrary text from the keyring provider.
func keyringError(err error) error {
	var name string
	if e, ok := errors.AsType[dbus.Error](err); ok {
		name = e.Name
	}
	switch {
	case errors.Is(err, os.ErrPermission), name == "org.freedesktop.DBus.Error.AccessDenied":
		return errors.New("OS keyring access denied. An agent sandbox may be blocking D-Bus. Request one-time permission for this command or run it in your desktop terminal")
	case errors.Is(err, os.ErrNotExist), errors.Is(err, syscall.ECONNREFUSED), errors.Is(err, exec.ErrNotFound):
		return errors.New("OS keyring unavailable. Cannot reach the D-Bus session bus. Run blobhound in your desktop session")
	case name == "org.freedesktop.DBus.Error.ServiceUnknown", name == "org.freedesktop.DBus.Error.NameHasNoOwner":
		return errors.New("OS keyring unavailable. Start your Secret Service provider (org.freedesktop.secrets) in this desktop session")
	case name == "org.freedesktop.Secret.Error.IsLocked":
		return errors.New("OS keyring is locked. Unlock it in your desktop session and try again")
	default:
		return errors.New("OS keyring unavailable. Check your desktop keyring and any pending unlock prompt")
	}
}
