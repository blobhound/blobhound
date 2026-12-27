//go:build !linux

package main

import (
	"errors"
	"os"
)

func keyringError(err error) error {
	if errors.Is(err, os.ErrPermission) {
		return errors.New("OS keyring access denied. Check your agent's permissions or run blobhound in your terminal")
	}
	return errors.New("OS keyring unavailable. Check your keyring and any pending unlock prompt in the same OS account")
}
