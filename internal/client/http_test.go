package client

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"blobhound/internal/api"
	"blobhound/internal/testapi"
	"blobhound/internal/vault"
)

func testConfig(base string) Config {
	return Config{API: base, AllowLoopbackHTTP: true}
}

func getBytes(ctx context.Context, c *Client, id string) ([]byte, error) {
	r, err := c.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	b, err := io.ReadAll(r)
	if closeErr := r.Close(); err == nil {
		err = closeErr
	}
	return b, err
}

const testObject = "0123456789abcdef0123456789abcdef"

func mockClient(t *testing.T, handler http.Handler) *Client {
	t.Helper()
	id, err := vault.Generate()
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(handler)
	t.Cleanup(s.Close)
	c, err := New(testConfig(s.URL), id)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestRequireHybridTLS(t *testing.T) {
	for _, tc := range []struct {
		name        string
		version     uint16
		group       tls.CurveID
		trust, want bool
	}{
		{"hybrid", tls.VersionTLS13, tls.X25519MLKEM768, true, true},
		{"untrusted certificate", tls.VersionTLS13, tls.X25519MLKEM768, false, false},
		{"classical only", tls.VersionTLS13, tls.X25519, true, false},
		{"old TLS", tls.VersionTLS12, tls.CurveP256, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := httptest.NewUnstartedServer(testapi.Handler(t))
			s.Config.ErrorLog = log.New(io.Discard, "", 0)
			s.TLS = &tls.Config{MaxVersion: tc.version, CurvePreferences: []tls.CurveID{tc.group}}
			s.StartTLS()
			defer s.Close()
			id, err := vault.Generate()
			if err != nil {
				t.Fatal(err)
			}
			c, err := New(testConfig(s.URL), id)
			if err != nil {
				t.Fatal(err)
			}
			pool := x509.NewCertPool()
			if tc.trust {
				pool.AddCert(s.Certificate())
			}
			c.http.Transport.(*http.Transport).TLSClientConfig.RootCAs = pool
			_, err = c.List(t.Context(), 1, "")
			if (err == nil) != tc.want {
				t.Fatalf("expected success=%v, got %v", tc.want, err)
			}
		})
	}
}

func TestStorageHandshakeRetry(t *testing.T) {
	var handshakes, requests atomic.Int32
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		b, err := io.ReadAll(r.Body)
		if err != nil || string(b) != "payload" || r.TLS.CurveID != tls.X25519MLKEM768 {
			t.Error("unexpected upload or TLS group")
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.TLS = &tls.Config{GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
		if handshakes.Add(1) == 1 {
			// A classical-only server must fail before receiving the PUT.
			return &tls.Config{CurvePreferences: []tls.CurveID{tls.X25519}}, nil
		}
		return nil, nil
	}}
	s.StartTLS()
	defer s.Close()
	id, err := vault.Generate()
	if err != nil {
		t.Fatal(err)
	}
	c, err := New(testConfig(s.URL), id)
	if err != nil {
		t.Fatal(err)
	}
	cfg := c.objects.Transport.(*http.Transport).TLSClientConfig
	cfg.RootCAs = x509.NewCertPool()
	cfg.RootCAs.AddCert(s.Certificate())
	req, err := http.NewRequestWithContext(t.Context(), "PUT", s.URL, strings.NewReader("payload"))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := c.objects.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if handshakes.Load() != 2 || requests.Load() != 1 || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("handshakes=%d requests=%d status=%d", handshakes.Load(), requests.Load(), resp.StatusCode)
	}
	// A local verification failure is terminal.
	untrusted := cfg.Clone()
	untrusted.RootCAs = x509.NewCertPool()
	conn, err := dialStorageTLS(t.Context(), "tcp", s.Listener.Addr().String(), untrusted)
	if conn != nil {
		_ = conn.Close()
	}
	if err == nil || handshakes.Load() != 3 || requests.Load() != 1 {
		t.Fatal("retried or accepted an untrusted certificate")
	}
}

func TestRejectRedirect(t *testing.T) {
	c := mockClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/objects" {
			t.Error("followed API redirect")
		}
		http.Redirect(w, r, "/capture", http.StatusTemporaryRedirect)
	}))
	if _, err := c.List(t.Context(), 1, ""); err == nil {
		t.Fatal("accepted redirect")
	}
}

func TestMalformedResponses(t *testing.T) {
	for name, response := range map[string]string{
		"missing items":        "{}",
		"duplicate items":      `{"items":[],"items":[]}`,
		"wrong case":           `{"Items":[]}`,
		"unknown field":        `{"items":[],"owner":"other"}`,
		"trailing JSON":        `{"items":[]}{}`,
		"cursor without items": `{"items":[],"next":"` + testObject + `"}`,
		"too many items":       `{"items":[{},{}]}`,
		"oversized":            `{"items":[]}` + strings.Repeat(" ", 66<<10),
	} {
		t.Run(name, func(t *testing.T) {
			c := mockClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.(http.Flusher).Flush() // omit the content length
				_, _ = io.WriteString(w, response)
			}))
			if _, err := c.List(t.Context(), 1, ""); err == nil {
				t.Fatal("accepted invalid response")
			}
		})
	}
}

func TestInvalidRequestsStayLocal(t *testing.T) {
	c := mockClient(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("invalid input reached API")
	}))
	ctx := t.Context()
	for _, id := range []string{"", "../escape", strings.ToUpper(testObject), testObject + "?extra"} {
		if _, err := c.Get(ctx, id); err == nil {
			t.Error("get accepted invalid ID")
		}
		if _, err := c.Inspect(ctx, id); err == nil {
			t.Error("inspect accepted invalid ID")
		}
		if err := c.Delete(ctx, id); err == nil {
			t.Error("delete accepted invalid ID")
		}
	}
	if _, err := c.List(ctx, 1, "?"); err == nil {
		t.Error("list accepted invalid cursor")
	}
	if _, err := c.List(ctx, 101, ""); err == nil {
		t.Error("list accepted oversized limit")
	}
	if _, err := c.Put(ctx, Metadata{Name: strings.Repeat("a", api.MaxMetadata)}, nil); err == nil {
		t.Error("put accepted oversized metadata")
	}
	if _, err := c.Put(ctx, Metadata{}, strings.NewReader("")); err == nil {
		t.Error("put accepted missing name")
	}
	// Do not stage the whole stream or spend a reservation on an oversized file.
	src := io.LimitReader(rand.Reader, (16<<20)+1)
	if _, err := c.Put(ctx, Metadata{Name: "oversized.md"}, src); err == nil || !strings.Contains(err.Error(), "16 MiB") {
		t.Errorf("oversized stream: %v", err)
	}
}

func TestMaximumMetadata(t *testing.T) {
	c := testClient(t)
	base := Metadata{Name: "report", Description: "x"}
	b, err := json.Marshal(base)
	if err != nil {
		t.Fatal(err)
	}
	base.Description += strings.Repeat("a", api.MaxMetadata-len(b))
	got, err := c.Put(t.Context(), base, strings.NewReader(""))
	if err != nil {
		t.Fatal(err)
	}
	page, err := c.List(t.Context(), 1, "")
	if err != nil || len(page.Items) != 1 || page.Items[0].Description != base.Description {
		t.Fatalf("maximum metadata did not round trip: %v", err)
	}
	if data, err := getBytes(t.Context(), c, got.ID); err != nil || len(data) != 0 {
		t.Fatalf("failed to recover empty content: %v", err)
	}
}

func TestGetVerifiesBeforeReturning(t *testing.T) {
	for _, what := range []string{"metadata", "size", "ID", "truncated", "oversized", "edited"} {
		t.Run(what, func(t *testing.T) {
			backend := testapi.Handler(t)
			c := mockClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					backend.ServeHTTP(w, r)
					return
				}
				rr := httptest.NewRecorder()
				backend.ServeHTTP(rr, r)
				if strings.HasPrefix(r.URL.Path, "/v2/transfers/") {
					data := rr.Body.Bytes()
					switch what {
					case "truncated":
						data = data[:len(data)-1]
					case "oversized":
						data = append(data, 0)
					case "edited":
						data[0] ^= 1
					default:
						t.Error("downloaded content before authenticating record")
					}
					if _, err := w.Write(data); err != nil {
						t.Error(err)
					}
					return
				}
				var record api.Record
				if err := json.Unmarshal(rr.Body.Bytes(), &record); err != nil {
					t.Error(err)
					return
				}
				switch what {
				case "metadata":
					record.Signature[12] ^= 1
				case "size", "ID":
					var m api.Manifest
					if err := json.Unmarshal(record.Manifest, &m); err != nil {
						t.Error(err)
						return
					}
					if what == "size" {
						m.Size++
					} else {
						m.ID = testObject
					}
					record.Manifest, _ = json.Marshal(m)
				}
				if err := json.NewEncoder(w).Encode(record); err != nil {
					t.Error(err)
				}
			}))
			item, err := c.Put(t.Context(), Metadata{Name: "example"}, strings.NewReader("private data"))
			if err != nil {
				t.Fatal(err)
			}
			if plain, err := c.Get(t.Context(), item.ID); err == nil || plain != nil {
				t.Fatal("returned unauthenticated bytes")
			}
		})
	}
}

// The manifest here is genuinely signed, including the digest of the damaged
// stream. Get must independently authenticate the entire stream before returning.
func TestGetRejectsInvalidSignedContent(t *testing.T) {
	for _, tc := range []string{"last chunk", "wrong recipient", "wrong size", "wrong object", "bad metadata", "missing name"} {
		t.Run(tc, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("TMPDIR", dir)
			var record api.Record
			var content bytes.Buffer
			backend := testapi.Handler(t)
			c := mockClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/v2/objects/"):
					if err := json.NewEncoder(w).Encode(record); err != nil {
						t.Error(err)
					}
				case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/v2/transfers/"):
					if _, err := w.Write(content.Bytes()); err != nil {
						t.Error(err)
					}
				default:
					backend.ServeHTTP(w, r)
				}
			}))
			item, err := c.Put(t.Context(), Metadata{Name: "file"}, strings.NewReader("test"))
			if err != nil {
				t.Fatal(err)
			}

			recipient := c.id
			if tc == "wrong recipient" {
				recipient, err = vault.Generate()
				if err != nil {
					t.Fatal(err)
				}
			}
			src := strings.Repeat("x", 2<<16)
			if err := recipient.Encrypt(&content, strings.NewReader(src)); err != nil {
				t.Fatal(err)
			}
			var sealed bytes.Buffer
			meta := `{"name":"file"}`
			if tc == "missing name" {
				meta = "{}"
			}
			if err := c.id.Encrypt(&sealed, strings.NewReader(meta)); err != nil {
				t.Fatal(err)
			}
			m := api.Manifest{ID: item.ID, Size: int64(len(src)), CipherSize: int64(content.Len()), Metadata: sealed.Bytes()}
			switch tc {
			case "last chunk":
				content.Bytes()[content.Len()-1] ^= 1
			case "wrong size":
				m.Size--
			case "wrong object":
				m.ID = testObject
			case "bad metadata":
				m.Metadata[0] ^= 1
			}
			digest := sha256.Sum256(content.Bytes())
			m.Digest = digest[:]
			record.Signed, err = c.id.Sign(m)
			if err != nil {
				t.Fatal(err)
			}
			record.CreatedAt = time.Now()
			r, err := c.Get(t.Context(), item.ID)
			if r != nil || err == nil {
				t.Fatal("returned a stream for invalid signed content")
			}
			if (tc == "last chunk" || tc == "wrong size" || tc == "wrong recipient") && !errors.Is(err, errIntegrity) {
				t.Fatalf("did not reach file verification: %v", err)
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
				t.Fatal("left temporary files after failed verification")
			}
		})
	}
}

func TestStorageRedirectAndCommitFailures(t *testing.T) {
	for _, tc := range []string{"reserve", "PUT", "commit", "changed receipt", "GET"} {
		t.Run(tc, func(t *testing.T) {
			h := testapi.Handler(t)
			c := mockClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/capture":
					t.Error("followed storage redirect")
				case strings.HasPrefix(r.URL.Path, "/v2/transfers/") && r.Method == tc:
					http.Redirect(w, r, "/capture", http.StatusTemporaryRedirect)
				case strings.HasSuffix(r.URL.Path, "/"+tc):
					w.WriteHeader(http.StatusForbidden)
				case tc == "changed receipt" && strings.HasSuffix(r.URL.Path, "/commit"):
					w.WriteHeader(http.StatusCreated)
					_, _ = io.WriteString(w, "{}")
				default:
					h.ServeHTTP(w, r)
				}
			}))
			item, err := c.Put(t.Context(), Metadata{Name: "file"}, strings.NewReader("test"))
			if tc == "GET" {
				if err != nil {
					t.Fatal(err)
				}
				_, err = c.Get(t.Context(), item.ID)
			}
			if err == nil {
				t.Fatal("reported success for failed transfer")
			}
		})
	}
}

func TestCancelledTransferStaysLocal(t *testing.T) {
	c := mockClient(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("cancelled operation reached network")
	}))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.Put(ctx, Metadata{Name: "file"}, strings.NewReader("test")); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancelled upload, got %v", err)
	}
	if _, err := c.Search(ctx, SearchOptions{Query: "file"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancelled search, got %v", err)
	}
}
