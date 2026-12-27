package client

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"io"
	"os"
	"strings"
	"testing"

	"blobhound/internal/testapi"
	"blobhound/internal/vault"
)

// TestExternalAPI deliberately requires a test endpoint. Never touch
// a developer's configured identity or regular API when running go test.
func TestExternalAPI(t *testing.T) {
	if os.Getenv("BLOBHOUND_RUN_INTEGRATION") != "1" {
		t.Skip("requires a dedicated test API")
	}
	cfg := Config{API: os.Getenv("BLOBHOUND_TEST_URL")}
	testRoundTrip(t, cfg)
}

func TestLargeNonSeekableStream(t *testing.T) {
	testRoundTrip(t, testConfig(testapi.NewHosted(t)))
}

func testRoundTrip(t *testing.T, cfg Config) {
	hosted := cfg.S3 == nil
	ctx := t.Context()
	var id *vault.Identity
	var err error
	inbox := os.Getenv("BLOBHOUND_TEST_INBOX")
	if hosted && inbox == "" {
		id, err = vault.Recover(testapi.TestBundle(t))
	} else {
		id, err = vault.Generate()
	}
	if err != nil {
		t.Fatal(err)
	}
	writer, err := New(cfg, id)
	if err != nil {
		t.Fatal(err)
	}
	if hosted && inbox != "" {
		if _, err := writer.Put(ctx, Metadata{Name: "before-verification"}, strings.NewReader("")); err != httpError(428) {
			t.Fatal("missing email gate")
		}
		email := testapi.TestAddress()
		if err := writer.RequestCode(ctx, email); err != nil {
			t.Fatal(err)
		}
		if err := writer.VerifyCode(ctx, string(testapi.TestCode(t, email))); err != nil {
			t.Fatal(err)
		}
	}
	// At the plaintext ceiling, encryption forces a third, short chunk.
	const size = 16 << 20
	want := sha256.New()
	src := io.TeeReader(io.LimitReader(rand.Reader, size), want)
	item, err := writer.Put(ctx, Metadata{Name: "report.bin", Project: "Atlas", Description: "airfare and lodging"}, src)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := writer.Delete(ctx, item.ID); err != nil {
			t.Error(err)
		} else if _, err := writer.Inspect(ctx, item.ID); err == nil || !strings.Contains(err.Error(), "HTTP 404") {
			t.Errorf("expected 404 after deletion: %v", err)
		}
	}()
	plain, err := writer.Put(ctx, Metadata{Name: "flights.txt", Project: "Atlas"}, strings.NewReader(""))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := writer.Delete(ctx, plain.ID); err != nil {
			t.Error(err)
		}
	}()
	secret, err := id.KeyringSecret()
	if err != nil {
		t.Fatal(err)
	}
	restored, err := vault.FromKeyring(secret)
	clear(secret)
	if err != nil {
		t.Fatal(err)
	}
	cfg.CacheDir = t.TempDir()
	reader, err := New(cfg, restored)
	if err != nil {
		t.Fatal(err)
	}
	// A restored identity must also be able to upload without requesting another code.
	if hosted && inbox != "" {
		probe, err := reader.Put(ctx, Metadata{Name: "restored"}, strings.NewReader("ok"))
		if err != nil {
			t.Fatal(err)
		}
		if err = reader.Delete(ctx, probe.ID); err != nil {
			t.Fatal(err)
		}
	}
	// The list carries no scores. All matching occurs on the restored client.
	after := ""
	for _, id := range []string{min(item.ID, plain.ID), max(item.ID, plain.ID)} {
		page, err := reader.List(ctx, 1, after)
		if err != nil || len(page.Items) != 1 || page.Items[0].ID != id || page.Items[0].Score != nil {
			t.Fatalf("unexpected list page: %v", err)
		}
		if after == "" && page.Next != id || after != "" && page.Next != "" {
			t.Fatal("incorrect search cursor")
		}
		after = page.Next
	}
	hits, err := reader.Search(ctx, SearchOptions{Query: "flights hotels", Project: "Atlas"})
	if err != nil || len(hits.Items) != 2 {
		t.Fatalf("expected semantic and keyword matches: %v", err)
	}
	hits, err = reader.Search(ctx, SearchOptions{Query: "flights hotels", KeywordOnly: true})
	if err != nil || len(hits.Items) != 1 || hits.Items[0].ID != plain.ID {
		t.Fatalf("unexpected keyword results: %v", err)
	}
	r, err := reader.Get(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	got := sha256.New()
	n, err := io.Copy(got, r)
	if closeErr := r.Close(); err != nil || closeErr != nil || n != size || !bytes.Equal(got.Sum(nil), want.Sum(nil)) {
		t.Fatal("stream integrity")
	}
	other, err := vault.Generate()
	if err != nil {
		t.Fatal(err)
	}
	stranger, err := New(cfg, other)
	if err != nil {
		t.Fatal(err)
	}
	if hosted {
		if _, err := stranger.Inspect(ctx, item.ID); err != httpError(428) {
			t.Fatalf("unverified inspect: %v", err)
		}
		if _, err := stranger.Search(ctx, SearchOptions{Query: "flights"}); err != httpError(428) {
			t.Fatalf("unverified search: %v", err)
		}
		if err := stranger.Delete(ctx, item.ID); err != httpError(428) {
			t.Fatalf("unverified delete: %v", err)
		}
	} else if _, err := stranger.Inspect(ctx, item.ID); err == nil || !strings.Contains(err.Error(), "HTTP 404") {
		t.Errorf("unexpected cross-tenant response: %v", err)
	}
}
