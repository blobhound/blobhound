package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"blobhound/internal/api"
	"blobhound/internal/vault"
	"github.com/zalando/go-keyring"
	"golang.org/x/term"
)

const service = "blobhound-alpha"
const keyringPrefix = "blobhound-keyring-v1:"
const guideURL = "https://blobhound.ai/guide"

func keyringError(err error) error {
	message := keyringMessage(err)
	if errors.Is(err, keyring.ErrNotFound) {
		message = "identity entry missing from this OS keyring. Check the original account and keyring or restore your encrypted backup to a new path"
	}
	return errors.New(message + ". See " + guideURL + "#keyring-access")
}

func identityPath() (string, error) {
	if path := os.Getenv("BLOBHOUND_IDENTITY"); path != "" {
		return path, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "blobhound", "identity"), nil
}

func bounded(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, vault.MaxBundle+1))
	if err != nil || len(b) > vault.MaxBundle {
		return nil, errors.New("invalid or oversized secret input")
	}
	return b, nil
}

func privateFile(path string) ([]byte, error) {
	info, err := os.Lstat(path) // #nosec G703 -- this is a user-selected local identity or secret path
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("secret must be a regular file without symlinks")
	}
	f, err := os.Open(path) // #nosec G304 G703 -- local config, verify opened file before reading
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, errors.New("secret file changed while opening")
	}
	if runtime.GOOS != "windows" && opened.Mode().Perm()&0077 != 0 {
		return nil, errors.New("restrict secret file permissions to 0600")
	}
	return bounded(f)
}

func passphrase(ctx context.Context, confirm bool) ([]byte, error) {
	if path := os.Getenv("BLOBHOUND_PASSPHRASE_FILE"); path != "" {
		b, err := privateFile(path)
		if err != nil {
			return nil, errors.New("cannot read private passphrase file")
		}
		return bytes.TrimRight(b, "\r\n"), nil
	}
	// Use the terminal separately from the binary stdin and stdout streams.
	file := os.Stdin
	if !term.IsTerminal(int(file.Fd())) {
		file = os.Stderr
	}
	if !term.IsTerminal(int(file.Fd())) {
		return nil, errors.New("use a terminal or set BLOBHOUND_PASSPHRASE_FILE")
	}
	return promptPassphrase(confirm, func(prompt string) ([]byte, error) {
		return readHidden(ctx, file, prompt)
	})
}

func promptPassphrase(confirm bool, read func(string) ([]byte, error)) ([]byte, error) {
	p, err := read("Recovery passphrase: ")
	if err != nil {
		clear(p)
		return nil, errors.New("cannot read passphrase")
	}
	if confirm {
		again, err := read("Confirm passphrase: ")
		defer clear(again)
		if err != nil || !bytes.Equal(p, again) {
			clear(p)
			return nil, errors.New("passphrases do not match")
		}
	}
	return p, nil
}

func loadIdentity(ctx context.Context) (*vault.Identity, error) {
	return readIdentity(ctx, true)
}

func readIdentity(ctx context.Context, allowPrompt bool) (*vault.Identity, error) {
	path, err := identityPath()
	if err != nil {
		return nil, err
	}
	data, err := privateFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("no identity, run blobhound init or recover. See " + guideURL + "#keys")
	}
	if err != nil {
		return nil, err
	}
	defer clear(data)
	if slot, ok := strings.CutPrefix(string(data), keyringPrefix); ok && api.ValidID(slot) {
		s, err := keyring.Get(service, slot)
		if err != nil {
			return nil, keyringError(err)
		}
		return vault.FromKeyring([]byte(s))
	}
	if !bytes.HasPrefix(data, []byte("age-encryption.org/v1\n")) {
		return nil, errors.New("unsupported identity format")
	}
	if !allowPrompt && os.Getenv("BLOBHOUND_PASSPHRASE_FILE") == "" {
		return nil, errors.New("encrypted file identity requires BLOBHOUND_PASSPHRASE_FILE for noninteractive use")
	}
	p, err := passphrase(ctx, false)
	if err != nil {
		return nil, err
	}
	defer clear(p)
	return vault.Recover(data, p)
}

func storeIdentity(ctx context.Context, path string, id *vault.Identity, bundle []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	switch os.Getenv("BLOBHOUND_IDENTITY_MODE") {
	case "file":
		if bundle == nil {
			p, err := passphrase(ctx, true)
			if err != nil {
				return err
			}
			defer clear(p)
			bundle, err = id.Export(p)
			if err != nil {
				return err
			}
		}
		return writeNew(path, bytes.NewReader(bundle))
	case "", "keyring":
		var raw [16]byte
		rand.Read(raw[:])
		slot := hex.EncodeToString(raw[:])
		secret, err := id.KeyringSecret()
		if err != nil {
			return err
		}
		defer clear(secret)
		if err := keyring.Set(service, slot, string(secret)); err != nil {
			return keyringError(err)
		}
		if err := writeNew(path, strings.NewReader(keyringPrefix+slot)); err != nil {
			_ = keyring.Delete(service, slot)
			return err
		}
		return nil
	default:
		return errors.New("BLOBHOUND_IDENTITY_MODE must be keyring or file")
	}
}

func identityCommand(ctx context.Context, cmd string) error {
	path, err := identityPath()
	if err != nil {
		return err
	}
	if cmd == "export" {
		if term.IsTerminal(int(os.Stdout.Fd())) {
			return errors.New("redirect the encrypted bundle to a private file or pipe")
		}
		id, err := loadIdentity(ctx)
		if err != nil {
			return err
		}
		p, err := passphrase(ctx, true)
		if err != nil {
			return err
		}
		defer clear(p)
		b, err := id.Export(p)
		if err != nil {
			return err
		}
		_, err = os.Stdout.Write(b)
		return err
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return errors.New("identity path already exists or is inaccessible")
	}
	var id *vault.Identity
	var bundle []byte
	if cmd == "recover" {
		bundle, err = bounded(commandInput{ctx, os.Stdin})
		if err != nil {
			return err
		}
		var p []byte
		p, err = passphrase(ctx, false)
		if err != nil {
			return err
		}
		defer clear(p)
		id, err = vault.Recover(bundle, p)
	} else {
		id, err = vault.Generate()
	}
	if err != nil {
		return err
	}
	if err := storeIdentity(ctx, path, id, bundle); err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "Back up this identity using blobhound export.")
	return printResult(map[string]string{"owner": id.Owner(), "identity": path}, nil)
}
