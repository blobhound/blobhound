//go:build !linux

package main

import (
	"errors"
	"os"
)

func keyringMessage(err error) string {
	if errors.Is(err, os.ErrPermission) {
		return "OS keyring access denied. Check your agent's permissions or run blobhound in your terminal"
	}
	return "OS keyring unavailable. Check your keyring and any pending unlock prompt in the same OS account"
}
