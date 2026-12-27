package main

import (
	"crypto/rand"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"
)

func TestVerificationCommand(t *testing.T) {
	t.Setenv("DO_NOT_TRACK", "1")
	keyring.MockInit()
	t.Cleanup(keyring.MockRestore)
	dir := t.TempDir()
	t.Setenv("BLOBHOUND_IDENTITY_MODE", "keyring")
	t.Setenv("BLOBHOUND_IDENTITY", filepath.Join(dir, "id"))
	t.Setenv("BLOBHOUND_ALLOW_LOOPBACK_HTTP", "1")
	t.Setenv("BLOBHOUND_STORAGE", "hosted")
	original := os.Stdin
	defer func() { os.Stdin = original }()
	verify := func(input string, flags ...string) error {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = r.Close() }()
		_, _ = io.WriteString(w, input)
		_ = w.Close()
		os.Stdin = r
		return run(t.Context(), append([]string{"verify"}, flags...))
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.Method != "POST" || r.Header.Get("Blobhound-Signature") == "" || r.URL.RawQuery != "" {
			t.Error("expected signed verification")
		}
		switch r.URL.Path {
		case "/v2/email/request":
			if string(b) != `{"email":"test@example.org"}` {
				w.WriteHeader(400)
				return
			}
		case "/v2/email/verify":
			if string(b) != `{"code":"01234567"}` {
				w.WriteHeader(422)
				return
			}
		default:
			t.Error("unexpected route")
		}
		w.WriteHeader(204)
	}))
	defer server.Close()
	t.Setenv("BLOBHOUND_URL", server.URL)
	if err := run(t.Context(), []string{"init"}); err != nil {
		t.Fatal(err)
	}
	if err := verify("test@example.org\n01234567\n"); err != nil {
		t.Fatal(err)
	}
	if err := verify("test@example.org", "--request-only"); err != nil {
		t.Fatal(err)
	}
	if err := verify("01234567", "--code-only"); err != nil {
		t.Fatal(err)
	}
	for _, input := range []string{"", "private@example.org", "test@example.org\nprivate"} {
		if err := verify(input); err == nil || strings.Contains(diagnostic(err), "private") {
			t.Fatal("missing or unsafe email error")
		}
	}
	if verify("", "--request-only", "--code-only") == nil {
		t.Fatal("both modes")
	}
	t.Setenv("BLOBHOUND_STORAGE", "s3")
	t.Setenv("BLOBHOUND_S3_ENDPOINT", server.URL)
	t.Setenv("BLOBHOUND_S3_BUCKET", "private-bucket")
	t.Setenv("BLOBHOUND_S3_STYLE", "path")
	t.Setenv("AWS_REGION", "us-east-1")
	t.Setenv("AWS_ACCESS_KEY_ID", "fixture")
	t.Setenv("AWS_SECRET_ACCESS_KEY", rand.Text())
	if err := verify("test@example.org\n01234567"); err == nil || !strings.Contains(err.Error(), "S3") {
		t.Fatal("verification in S3 mode")
	}
	t.Setenv("BLOBHOUND_STORAGE", "")
	t.Setenv("BLOBHOUND_S3_BUCKET", "")
	if err := run(t.Context(), []string{"list"}); err == nil || !strings.Contains(err.Error(), "S3") {
		t.Fatal("fell back to hosted")
	}
}
