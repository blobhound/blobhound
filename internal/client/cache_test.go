package client

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"blobhound/internal/api"
	"blobhound/internal/testapi"
	"blobhound/internal/vault"
)

func TestEncryptedIncrementalSearch(t *testing.T) {
	ctx := t.Context()
	h := testapi.Handler(t)
	requests := make(chan string, 10)
	var unavailable atomic.Bool
	writer := mockClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/changes" {
			requests <- r.RequestURI
			if unavailable.Load() {
				w.WriteHeader(503)
				return
			}
		} else if r.Method == "GET" {
			t.Error("unexpected full list or file request")
		}
		h.ServeHTTP(w, r)
	}))
	cfg := testConfig(strings.TrimSuffix(writer.base, "/v2"))
	cfg.CacheDir = filepath.Join(t.TempDir(), "cache")
	search := func(target string, ids ...string) {
		t.Helper()
		// Reopen the cache as a new CLI process would do.
		c, err := New(cfg, writer.id)
		if err != nil {
			t.Fatal(err)
		}
		hits, err := c.Search(ctx, SearchOptions{Query: "flights and hotels"})
		if err != nil || len(hits.Items) != len(ids) {
			t.Fatalf("search: %v, %+v", err, hits)
		}
		for i, id := range ids {
			if hits.Items[i].ID != id {
				t.Fatal("wrong search result")
			}
		}
		select {
		case got := <-requests:
			if got != target {
				t.Fatalf("got %s, want %s", got, target)
			}
		default:
			t.Fatal("cache served without contacting service")
		}
	}
	put := func() string {
		t.Helper()
		it, err := writer.Put(ctx, Metadata{Name: "private-scan.pdf", Description: "Airfare and lodging"}, strings.NewReader("secret"))
		if err != nil {
			t.Fatal(err)
		}
		return it.ID
	}
	first := put()
	search("/v2/changes", first)
	c, err := New(cfg, writer.id)
	if err != nil {
		t.Fatal(err)
	}
	path := c.cachePath()
	file, err := os.Stat(path)
	if err != nil || file.Mode().Perm() != 0600 {
		t.Fatal("expected private cache")
	}
	raw, err := os.ReadFile(path) // #nosec G304 -- isolated test cache
	if err != nil || bytes.Contains(raw, []byte(first)) || bytes.Contains(raw, []byte("private-scan")) || bytes.Contains(raw, []byte("Airfare")) {
		t.Fatal("plaintext in cache")
	}
	search("/v2/changes?after=1", first)
	other, err := vault.Generate()
	if err != nil {
		t.Fatal(err)
	}
	stranger, err := New(cfg, other)
	if err != nil || stranger.cachePath() == path || stranger.loadSnapshot(path).Revision != 0 {
		t.Fatal("cache crossed identities")
	}
	cfg2 := cfg
	cfg2.API = "https://other.example.com"
	separate, err := New(cfg2, writer.id)
	if err != nil || separate.cachePath() == path {
		t.Fatal("cache crossed endpoints")
	}
	if err := os.WriteFile(separate.cachePath(), raw, 0600); err != nil { // #nosec G703 -- test-owned temporary cache path
		t.Fatal(err)
	}
	if separate.loadSnapshot(separate.cachePath()).Revision != 0 {
		t.Fatal("accepted cache copied between endpoints")
	}
	second := put()
	search("/v2/changes?after=1", second, first)
	if err := writer.Delete(ctx, first); err != nil {
		t.Fatal(err)
	}
	unavailable.Store(true)
	if _, err := c.Search(ctx, SearchOptions{Query: "airfare"}); err == nil || c.loadSnapshot(path).Revision != 2 {
		t.Fatal("failed sync used or updated stale results")
	}
	<-requests
	unavailable.Store(false)
	search("/v2/changes?after=2", second)
	if len(c.loadSnapshot(path).Items) != 1 {
		t.Fatal("did not prune deletion")
	}
	raw[len(raw)-1] ^= 1
	if err := os.WriteFile(path, raw, 0600); err != nil { // #nosec G703 -- test-owned temporary cache path
		t.Fatal(err)
	}
	search("/v2/changes", second)
	s := c.loadSnapshot(path)
	s.Revision = 99
	c.saveSnapshot(path, s)
	search("/v2/changes?after=99", second)
	if got := <-requests; got != "/v2/changes" {
		t.Fatal("expected cursor reset")
	}
	if err := writer.Delete(ctx, second); err != nil {
		t.Fatal(err)
	}
	search("/v2/changes?after=3")
	search("/v2/changes?after=4")
}

func TestSearchRequiresVerifiedSync(t *testing.T) {
	for _, status := range []int{404, 428} {
		c := mockClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v2/changes" {
				t.Error("unexpected fallback after sync failure")
			}
			w.WriteHeader(status)
		}))
		c.cacheDir = t.TempDir()
		c.saveSnapshot(c.cachePath(), snapshot{Revision: 1, Items: map[string]Item{testObject: {ID: testObject, Metadata: Metadata{Name: "private"}}}})
		hits, err := c.Search(t.Context(), SearchOptions{Query: "private"})
		if err != httpError(status) || len(hits.Items) != 0 {
			t.Fatal("returned cached hits after failed sync")
		}
	}
}

func TestInvalidSync(t *testing.T) {
	c := testClient(t)
	for _, page := range []api.Changes{
		{}, {Changes: []api.Change{}, More: true},
		{Changes: make([]api.Change, 101)},
		{Changes: []api.Change{{ID: testObject, Revision: 0, Deleted: true}}},
		{Changes: []api.Change{{ID: "invalid", Revision: 1, Deleted: true}}},
		{Changes: []api.Change{{ID: testObject, Revision: 1}}},
		{Changes: []api.Change{{ID: testObject, Revision: 1, Record: &api.Record{}, Deleted: true}}},
		{Changes: []api.Change{{ID: testObject, Revision: 1, Record: &api.Record{}}}},
		{Changes: []api.Change{{ID: testObject, Revision: 1, Deleted: true}, {ID: testObject, Revision: 1, Deleted: true}}},
	} {
		if err := c.applyChanges(&snapshot{Items: map[string]Item{}}, page); err == nil {
			t.Error("accepted invalid sync")
		}
	}
}

func TestInvalidChangeNeverCached(t *testing.T) {
	h := testapi.Handler(t)
	c := mockClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/changes" {
			h.ServeHTTP(w, r)
			return
		}
		page := api.Changes{Changes: []api.Change{{ID: testObject, Revision: 1, Record: &api.Record{}}}}
		if err := json.NewEncoder(w).Encode(page); err != nil {
			t.Error(err)
		}
	}))
	c.cacheDir = t.TempDir()
	if _, err := c.Search(t.Context(), SearchOptions{Query: "travel"}); err == nil {
		t.Fatal("accepted unverified record")
	}
	if _, err := os.Stat(c.cachePath()); !os.IsNotExist(err) {
		t.Fatal("cached unverified record")
	}
}

// Include authenticated cache reads, local ranking and a loopback sync
// with no changes. Exclude first sync, identity unlock and process startup.
func BenchmarkCachedSearch(b *testing.B) {
	id, err := vault.Generate()
	if err != nil {
		b.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.RequestURI != "/v2/changes?after=10000" {
			b.Error("expected incremental sync")
		}
		if _, err := io.WriteString(w, `{"changes":[],"more":false}`); err != nil {
			b.Error(err)
		}
	}))
	defer server.Close()
	cfg := testConfig(server.URL)
	cfg.CacheDir = b.TempDir()
	c, err := New(cfg, id)
	if err != nil {
		b.Fatal(err)
	}
	s := snapshot{Revision: 10000, Items: make(map[string]Item)}
	for i := range 10000 {
		key := fmt.Sprintf("%032x", i)
		m := Metadata{Name: fmt.Sprintf("scan-%d.pdf", i), Description: "Sourdough bread, yeast, flour", Tags: []string{"cooking"}}
		if i == 0 {
			m.Description = "Airfare and lodging"
			m.Tags = []string{"travel"}
		}
		s.Items[key] = Item{ID: key, Metadata: m, CreatedAt: time.Unix(int64(i), 0).UTC(), Encryption: "age-mlkem768x25519", Size: 2000}
	}
	c.saveSnapshot(c.cachePath(), s)
	for b.Loop() {
		hits, err := c.Search(b.Context(), SearchOptions{Query: "flights hotels"})
		if err != nil || len(hits.Items) == 0 || hits.Items[0].ID != strings.Repeat("0", 32) {
			b.Fatal("wrong result", err)
		}
	}
}
