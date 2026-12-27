package client

import (
	"bytes"
	"crypto/tls"
	"net/http"
	"net/http/httptest"

	"strings"
	"testing"
	"testing/synctest"
	"time"

	"blobhound/internal/testapi"
	"blobhound/internal/vault"
)

func TestRejectCleartextRemote(t *testing.T) {
	id, err := vault.Generate()
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"http://example.org", "http://localhost", "https://user:password@host", "https://host#x", "https://host?x", "http://127.0.0.1.example.org"} {
		if _, err := New(testConfig(u), id); err == nil {
			t.Error("accepted untrusted base")
		}
	}
	cfg := testConfig("http://127.0.0.1")
	cfg.AllowLoopbackHTTP = false
	if _, err := New(cfg, id); err == nil {
		t.Error("implicit HTTP fallback")
	}
}

func TestEndpointPaths(t *testing.T) {
	id, err := vault.Generate()
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{API: "https://api.example.test:8443/"}
	c, err := New(cfg, id)
	if err != nil || c.base != "https://api.example.test:8443/v2" {
		t.Fatalf("expected the API origin: %v", err)
	}
	for _, path := range []string{"/v2", "/prefix/"} {
		cfg.API = "https://api.example.test" + path
		if _, err := New(cfg, id); err == nil {
			t.Errorf("accepted API path %q", path)
		}
	}
}

func TestExpiredSignedRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		id, err := vault.Generate()
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodGet, "https://example.test/v2/objects?limit=1", nil)
		req.RequestURI = req.URL.RequestURI()
		if err := id.Authenticate(req, nil); err != nil {
			t.Fatal(err)
		}
		time.Sleep(61 * time.Second)
		w := httptest.NewRecorder()
		testapi.Handler(t).ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatal("expired signed request was accepted")
		}
	})
}

func TestRequestBindingAndReplay(t *testing.T) {
	id, err := vault.Generate()
	if err != nil {
		t.Fatal(err)
	}
	h := testapi.Handler(t)
	body := []byte(`{"query":"test"}`)
	r, err := http.NewRequestWithContext(t.Context(), "POST", "https://example.test/v2/objects/"+testObject+"/reserve", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := id.Authenticate(r, body); err != nil {
		t.Fatal(err)
	}
	do := func(method, target string, data []byte, headers http.Header) int {
		req := httptest.NewRequest(method, target, bytes.NewReader(data))
		req.TLS = &tls.ConnectionState{}
		req.Header = headers.Clone()
		req.RequestURI = req.URL.RequestURI()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}
	for _, tc := range []struct {
		method, target string
		data           []byte
	}{
		{"DELETE", r.URL.String(), body}, {"POST", r.URL.String() + "?x", body},
		{"POST", "https://other.test/v2/objects/" + testObject + "/reserve", body}, {"POST", r.URL.String(), nil},
	} {
		if do(tc.method, tc.target, tc.data, r.Header) != 401 {
			t.Error("accepted a substituted request")
		}
	}
	if do("POST", r.URL.String(), body, nil) != 401 {
		t.Error("accepted unsigned request")
	}
	if do("POST", r.URL.String(), body, r.Header) != 400 {
		t.Error("signed request did not reach input validation")
	}
	if do("POST", r.URL.String(), body, r.Header) != 401 {
		t.Error("accepted replay")
	}
}

func TestTenantIsolation(t *testing.T) {
	ctx := t.Context()
	writer := testClient(t)
	other, err := vault.Generate()
	if err != nil {
		t.Fatal(err)
	}
	stranger, err := New(testConfig(strings.TrimSuffix(writer.base, "/v2")), other)
	if err != nil {
		t.Fatal(err)
	}
	item, err := writer.Put(ctx, Metadata{Name: "one"}, strings.NewReader("private"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stranger.Get(ctx, item.ID); err == nil {
		t.Fatal("cross-owner download")
	}
	if _, err := stranger.Inspect(ctx, item.ID); err == nil {
		t.Fatal("cross-owner inspect")
	}
	if err := stranger.Delete(ctx, item.ID); err == nil {
		t.Fatal("cross-owner deletion")
	}
	if got, err := stranger.Search(ctx, SearchOptions{Query: "one"}); err != nil || len(got.Items) != 0 {
		t.Fatal("cross-owner search")
	}
	if data, err := getBytes(ctx, writer, item.ID); err != nil || string(data) != "private" {
		t.Fatal("lost original")
	}
}

func TestFailedTransferCannotCommit(t *testing.T) {
	h := testapi.Handler(t)
	c := mockClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/commit") {
			t.Error("committed failed transfer")
		}
		if r.Method == "PUT" {
			http.Error(w, "private error with "+r.URL.RawQuery, http.StatusForbidden)
			return
		}
		h.ServeHTTP(w, r)
	}))
	if _, err := c.Put(t.Context(), Metadata{Name: "test"}, strings.NewReader("bytes")); err == nil || strings.Contains(err.Error(), "X-Amz") {
		t.Fatal("failed to redact storage error")
	}
}

func FuzzEndpoint(f *testing.F) {
	f.Add("https://example.org/path?x=60")
	f.Add("not a URL")
	f.Fuzz(func(t *testing.T, s string) {
		u, err := endpoint(s, false)
		if err == nil && (u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "") {
			t.Fatal("unsafe endpoint")
		}
	})
}
