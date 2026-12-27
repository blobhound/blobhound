package client

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"blobhound/internal/vault"
)

func bucketConfig(t *testing.T, h http.HandlerFunc) Config {
	t.Helper()
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	return Config{Storage: "s3", API: ":invalid", AllowLoopbackHTTP: true, CacheDir: t.TempDir(),
		S3: &S3Config{Endpoint: server.URL, Bucket: "test-bucket", Region: "us-east-1", AccessKey: "test-user", SecretKey: rand.Text(), SessionToken: "test-session"}}
}

func TestPersonalBucket(t *testing.T) {
	var mu sync.Mutex
	objects := map[string][]byte{}
	cfg := bucketConfig(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		data, err := io.ReadAll(r.Body)
		sum := sha256.Sum256(data)
		if err != nil || r.ContentLength != int64(len(data)) || r.Header.Get("X-Amz-Content-Sha256") != hex.EncodeToString(sum[:]) ||
			!strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=test-user/") ||
			r.Header.Get("X-Amz-Security-Token") != "test-session" || r.Header.Get("Blobhound-Key") != "" ||
			bytes.Contains(data, []byte("report.bin")) || bytes.Contains(data, []byte("airfare")) || strings.Contains(r.RequestURI, "flights") {
			t.Error("unexpected S3 authentication, digest or private data")
		}
		if r.URL.Path == "/test-bucket" {
			q := r.URL.Query()
			limit, err := strconv.Atoi(q.Get("max-keys"))
			prefix := q.Get("prefix")
			if err != nil || limit <= 0 || !strings.HasPrefix(prefix, "blobhound/v2/") || q.Get("list-type") != "2" {
				t.Error("wrong S3 list")
			}
			var keys []string
			for k := range objects {
				if strings.HasPrefix(k, prefix) && k > q.Get("start-after") {
					keys = append(keys, k)
				}
			}
			slices.Sort(keys)
			_, _ = fmt.Fprintf(w, "<ListBucketResult><IsTruncated>%t</IsTruncated>", len(keys) > limit)
			for _, k := range keys[:min(limit, len(keys))] {
				_, _ = fmt.Fprintf(w, "<Contents><Key>%s</Key></Contents>", k)
			}
			_, _ = fmt.Fprint(w, "</ListBucketResult>")
			return
		}
		key, ok := strings.CutPrefix(r.URL.Path, "/test-bucket/")
		if !ok || !strings.HasPrefix(key, "blobhound/v2/") {
			t.Error("wrong bucket path")
		}
		switch r.Method {
		case "PUT":
			if r.Header.Get("If-None-Match") != "*" || objects[key] != nil {
				t.Error("unexpected overwrite")
			}
			objects[key] = data
		case "GET":
			b, ok := objects[key]
			if !ok {
				w.WriteHeader(404)
				return
			}
			http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(b))
		case "DELETE":
			delete(objects, key)
			w.WriteHeader(204)
		default:
			t.Error("unexpected S3 request")
		}
	})
	testRoundTrip(t, cfg)
	testVersions(t, cfg)
	mu.Lock()
	defer mu.Unlock()
	if len(objects) != 0 {
		t.Fatal("left orphaned data")
	}
}

func TestBucketIntegrity(t *testing.T) {
	var mu sync.Mutex
	var object []byte
	var key string
	var reads int
	cfg := bucketConfig(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == "PUT" {
			key = strings.TrimPrefix(r.URL.Path, "/test-bucket/")
			object, _ = io.ReadAll(r.Body)
			if bytes.Contains(object, []byte("classified")) {
				t.Error("plaintext leaked to S3")
			}
		} else if r.URL.Query().Has("prefix") {
			_, _ = fmt.Fprintf(w, "<ListBucketResult><IsTruncated>false</IsTruncated><Contents><Key>%s</Key></Contents></ListBucketResult>", key)
		} else {
			reads++
			_, _ = w.Write(object)
		}
	})
	id, _ := vault.Generate()
	c, err := New(cfg, id)
	if err != nil || !c.UsingS3() {
		t.Fatal("invalid config")
	}
	ctx := t.Context()
	if c.RequestCode(ctx, "address@example.org") == nil || c.VerifyCode(ctx, "01234567") == nil {
		t.Fatal("allowed hosted enrollment")
	}
	item, err := c.Put(ctx, Metadata{Name: "classified.pdf"}, strings.NewReader("classified"))
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		results, err := c.Search(ctx, SearchOptions{Query: "classified"})
		if err != nil || len(results.Items) != 1 {
			t.Fatal("failed S3 sync")
		}
	}
	mu.Lock()
	if reads != 1 {
		t.Error("failed to reuse encrypted cache")
	}
	original := bytes.Clone(object)
	mu.Unlock()
	if _, err := c.Inspect(ctx, testObject); err == nil {
		t.Fatal("accepted substituted ID")
	}
	for _, offset := range []int{0, 4, 50, len(original) - 1} {
		mu.Lock()
		object = bytes.Clone(original)
		object[offset] ^= 1
		mu.Unlock()
		if r, err := c.Get(ctx, item.ID); err == nil || r != nil {
			t.Fatal("released corrupt S3 data")
		}
	}
	mu.Lock()
	key = "https://example.test/injected"
	mu.Unlock()
	if _, err := c.Search(ctx, SearchOptions{Query: "classified"}); err == nil {
		t.Fatal("stale or untrusted result")
	}
	cfg.S3.Bucket = "different-bucket"
	other, err := New(cfg, id)
	if err != nil || c.cachePath() == other.cachePath() {
		t.Fatal("shared personal bucket cache")
	}
}

func TestBucketErrors(t *testing.T) {
	ctx := t.Context()
	id, _ := vault.Generate()
	cfg := bucketConfig(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/leak" {
			t.Error("followed redirect")
		}
		if r.Method == "DELETE" {
			http.Redirect(w, r, "/leak", http.StatusTemporaryRedirect)
			return
		}
		if r.Method == "PUT" {
			http.Error(w, "sensitive provider error", http.StatusForbidden)
			return
		}
		if r.URL.Query().Has("prefix") {
			_, _ = fmt.Fprint(w, "<ListBucketResult/>")
			return
		}
		w.WriteHeader(404)
	})
	c, _ := New(cfg, id)
	if _, err := c.List(ctx, 1, ""); err == nil {
		t.Fatal("accepted malformed list")
	}
	if _, err := c.Put(ctx, Metadata{Name: "x"}, strings.NewReader("test")); err == nil || strings.Contains(err.Error(), "sensitive") {
		t.Fatal("provider error leaked")
	}
	if err := c.Delete(ctx, testObject); err == nil {
		t.Fatal("redirect accepted")
	}
	if _, err := c.Get(ctx, testObject); err == nil {
		t.Fatal("missing file")
	}
	cfg.S3.Style = "virtual"
	if _, err := New(cfg, id); err == nil {
		t.Fatal("accepted virtual HTTP")
	}
	cfg.S3.Endpoint = "https://example.test"
	virtual, err := New(cfg, id)
	if err != nil || virtual.bucket.root != "https://test-bucket.example.test" {
		t.Fatal("virtual host not selected")
	}
	for _, edit := range []func(*Config){
		func(c *Config) { c.Storage = "typo" },
		func(c *Config) { c.S3 = nil },
		func(c *Config) { c.S3.Endpoint = "https://a:b@example.test" },
		func(c *Config) { c.S3.Endpoint = "http://example.test" },
		func(c *Config) { c.S3.Bucket = "../bucket" },
		func(c *Config) { c.S3.Style = "typo" },
		func(c *Config) { c.S3.SecretKey = "" },
	} {
		bad := cfg
		settings := *cfg.S3
		bad.S3 = &settings
		edit(&bad)
		if _, err := New(bad, id); err == nil {
			t.Fatal("accepted invalid storage settings")
		}
	}
	if _, err := virtual.Get(ctx, "../invalid"); err == nil {
		t.Fatal("accepted invalid ID")
	}
}
