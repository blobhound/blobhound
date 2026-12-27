package client

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"blobhound/internal/api"
	"blobhound/internal/testapi"
)

func TestClientWirePrivacy(t *testing.T) {
	for _, keywordOnly := range []bool{false, true} {
		m := Metadata{Name: "secret-board-memo.txt", Description: "confidential forecast", Project: "pineapple-field", Source: "conversation-128", Tags: []string{"private-tag"}}
		const query = "How many apples will grow this fall?"
		const contents = "Orchard harvest estimates for 2026"
		h := testapi.Handler(t)
		c := mockClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			if r.Header.Get("Authorization") != "" {
				t.Error("unexpected bearer")
			}
			var headers bytes.Buffer
			if err := r.Header.Write(&headers); err != nil {
				t.Error(err)
			}
			wire := r.RequestURI + headers.String() + string(body)
			if strings.HasSuffix(r.URL.Path, "/reserve") || strings.HasSuffix(r.URL.Path, "/commit") {
				var s api.Signed
				var manifest api.Manifest
				if json.Unmarshal(body, &s) != nil || json.Unmarshal(s.Manifest, &manifest) != nil {
					t.Error("bad upload")
					return
				}
				wire += string(s.Manifest) + string(manifest.Metadata)
				if !bytes.HasPrefix(manifest.Metadata, []byte("age-encryption.org/v1\n")) {
					t.Error("expected age metadata")
				}
				if bytes.Contains(s.Manifest, []byte(`"embedding"`)) || bytes.Contains(s.Manifest, []byte(`"model"`)) {
					t.Error("unexpected embedding")
				}
			}
			if r.Method == "PUT" && !bytes.HasPrefix(body, []byte("age-encryption.org/v1\n")) {
				t.Error("expected age ciphertext")
			}
			if strings.HasSuffix(r.URL.Path, "/search") || (r.Method == http.MethodGet && len(body) > 0) {
				t.Error("unexpected search payload")
			}
			for _, secret := range []string{contents, query, m.Name, m.Description, m.Source, m.Project, m.Tags[0], "AGE-SECRET-KEY", "bh1_"} {
				if strings.Contains(wire, secret) {
					t.Error("secret on wire")
				}
			}
			h.ServeHTTP(w, r)
		}))
		if _, err := c.Put(t.Context(), m, strings.NewReader(contents)); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Search(t.Context(), SearchOptions{Fields: m.Fields, Query: query, KeywordOnly: keywordOnly}); err != nil {
			t.Fatal(err)
		}
	}
}
