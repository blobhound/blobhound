package testapi

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"blobhound/internal/api"
	"blobhound/internal/vault"
)

// Local tests supply a synthetic inbox. An external
// smoke test reuses a dedicated verified identity and sends no email.
func TestBundle(t testing.TB) ([]byte, []byte) {
	t.Helper()
	read := func(name string) []byte {
		path := os.Getenv(name)
		info, err := os.Lstat(path) // #nosec G703 -- explicit local test file
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > vault.MaxBundle {
			t.Fatalf("set %s to a private file for a dedicated verified test identity", name)
		}
		f, err := os.Open(path) // #nosec G304 G703 -- explicit local test file
		if err != nil {
			t.Fatal("cannot open test identity file")
		}
		defer func() { _ = f.Close() }()
		opened, err := f.Stat()
		if err != nil || !os.SameFile(info, opened) || opened.Mode().Perm()&0077 != 0 {
			t.Fatal("test identity file changed while opening")
		}
		b, err := io.ReadAll(io.LimitReader(f, vault.MaxBundle+1))
		if err != nil || len(b) > vault.MaxBundle {
			t.Fatal("invalid test identity file")
		}
		t.Cleanup(func() { clear(b) })
		return b
	}
	return read("BLOBHOUND_TEST_BUNDLE"), bytes.TrimRight(read("BLOBHOUND_TEST_PASSPHRASE_FILE"), "\r\n")
}

func TestAddress() string {
	var id [16]byte
	rand.Read(id[:])
	return hex.EncodeToString(id[:]) + "@example.test"
}

func TestCode(t testing.TB, address string) []byte {
	t.Helper()
	code, err := os.ReadFile(filepath.Join(os.Getenv("BLOBHOUND_TEST_INBOX"), address)) // #nosec G304 G703 -- paired local API fixture
	if err != nil || len(code) != 8 {
		t.Fatal("no verification code in test inbox")
	}
	return code
}

// NewHosted exercises enrollment in the standalone demo without network mail.
// The paired API tests cover expiry, rate limits and durable enforcement.
func NewHosted(t testing.TB) string {
	t.Helper()
	f := newFixture(t)
	f.inbox = t.TempDir()
	f.emailCodes = make(map[string]string)
	t.Setenv("BLOBHOUND_TEST_INBOX", f.inbox)
	s := httptest.NewServer(f)
	t.Cleanup(s.Close)
	return s.URL
}

// Called under the fixture lock after checking the request signature.
func (f *fixture) emailStatus(owner string, r *http.Request, body []byte) int {
	code, known := f.emailCodes[owner]
	switch r.Method + " " + r.RequestURI {
	case "POST /v2/email/request":
		var input struct{ Email string }
		if json.Unmarshal(body, &input) != nil || !strings.HasSuffix(input.Email, "@example.test") ||
			!api.ValidID(strings.TrimSuffix(input.Email, "@example.test")) {
			return http.StatusBadRequest
		}
		n, err := rand.Int(rand.Reader, big.NewInt(100000000))
		if err != nil {
			return http.StatusInternalServerError
		}
		code = fmt.Sprintf("%08d", n)
		if err := os.WriteFile(filepath.Join(f.inbox, input.Email), []byte(code), 0600); err != nil {
			return http.StatusInternalServerError
		}
		f.emailCodes[owner] = code
		return http.StatusNoContent
	case "POST /v2/email/verify":
		var input struct{ Code string }
		if code == "" || json.Unmarshal(body, &input) != nil || input.Code != code {
			return http.StatusUnprocessableEntity
		}
		f.emailCodes[owner] = ""
		return http.StatusNoContent
	}
	if !known || code != "" {
		return http.StatusPreconditionRequired
	}
	return 0
}
