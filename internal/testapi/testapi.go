// Package testapi supplies a disposable protocol fixture for CLI tests.

package testapi

import (
	"bytes"
	"cmp"
	"crypto/mldsa"

	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"

	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"blobhound/internal/api"
)

func New(t testing.TB) string {
	t.Helper()
	s := httptest.NewServer(Handler(t))
	t.Cleanup(s.Close)
	return s.URL
}

type fixture struct {
	inbox      string
	emailCodes map[string]string
	mu         sync.Mutex
	seen       map[string]bool

	pending   map[string]api.Upload
	files     map[string]string
	index     map[string]api.Record
	revisions map[string]int64
	changed   map[string]int64
	content   map[string][]byte
	t         testing.TB
}

func Handler(t testing.TB) http.Handler {
	return newFixture(t)
}

func newFixture(t testing.TB) *fixture {
	return &fixture{
		revisions: map[string]int64{}, changed: map[string]int64{}, seen: map[string]bool{},
		pending: map[string]api.Upload{}, files: map[string]string{}, index: map[string]api.Record{},
		content: map[string][]byte{}, t: t,
	}
}

func origin(r *http.Request) string {
	if r.TLS != nil {
		return "https://" + r.Host
	}
	return "http://" + r.Host
}

func (f *fixture) authenticate(r *http.Request, body []byte) string {
	pub, err := base64.StdEncoding.DecodeString(r.Header.Get("Blobhound-Key"))
	if err != nil {
		return ""
	}
	pk, err := mldsa.NewPublicKey(mldsa.MLDSA65(), pub)
	if err != nil {
		return ""
	}
	sig, err := base64.StdEncoding.DecodeString(r.Header.Get("Blobhound-Signature"))
	if err != nil {
		return ""
	}
	ts, n := r.Header.Get("Blobhound-Time"), r.Header.Get("Blobhound-Nonce")
	at, err := strconv.ParseInt(ts, 10, 64)
	now := time.Now().Unix()
	if err != nil || at < now-60 || at > now+60 || !api.ValidID(n) {
		return ""
	}
	sum := sha256.Sum256(body)
	message := strings.Join([]string{origin(r), r.Method, r.RequestURI, ts, n, hex.EncodeToString(sum[:])}, "\n")
	if mldsa.Verify(pk, []byte(message), sig, &mldsa.Options{Context: api.RequestContext}) != nil {
		return ""
	}
	owner := sha256.Sum256(pub)
	key := hex.EncodeToString(owner[:])
	if f.seen[key+n] {
		return ""
	}
	f.seen[key+n] = true
	return key
}

func (f *fixture) transfer(w http.ResponseWriter, r *http.Request, owner string, body []byte) {
	id, part, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/v2/transfers/"), "/")
	key := owner + "/" + id
	if r.Method == "GET" {
		if _, ok := f.index[key]; !ok {
			w.WriteHeader(404)
			return
		}
		if _, err := w.Write(f.content[key]); err != nil {
			f.t.Error(err)
		}
		return
	}
	sum := sha256.Sum256(body)
	var m api.Manifest
	if r.Method != "PUT" || json.Unmarshal(f.pending[key].Manifest, &m) != nil || part != strconv.Itoa(len(f.content[key])/api.ChunkSize) ||
		r.Header.Get("Blobhound-Chunk-SHA256") != hex.EncodeToString(sum[:]) || int64(len(body)) != min(m.CipherSize-int64(len(f.content[key])), api.ChunkSize) {
		w.WriteHeader(400)
		return
	}
	f.content[key] = append(f.content[key], body...)
	w.WriteHeader(204)
}

func (f *fixture) reply(w http.ResponseWriter, v any) {
	if err := json.NewEncoder(w).Encode(v); err != nil {
		f.t.Error(err)
	}
}

func (f *fixture) changes(w http.ResponseWriter, r *http.Request, owner string) {
	after, err := strconv.ParseInt(cmp.Or(r.URL.Query().Get("after"), "0"), 10, 64)
	if err != nil || after < 0 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if after > f.revisions[owner] {
		w.WriteHeader(http.StatusConflict)
		return
	}
	out := api.Changes{Changes: []api.Change{}}
	for key, rev := range f.changed {
		id, ok := strings.CutPrefix(key, owner+"/")
		if !ok || rev <= after {
			continue
		}
		ch := api.Change{Revision: rev, ID: id}
		if record, live := f.index[key]; live {
			ch.Record = &record
		} else {
			ch.Deleted = true
		}
		out.Changes = append(out.Changes, ch)
	}
	slices.SortFunc(out.Changes, func(a, b api.Change) int { return cmp.Compare(a.Revision, b.Revision) })
	if len(out.Changes) > api.MaxResults {
		out.More = true
		out.Changes = out.Changes[:api.MaxResults]
	}
	f.reply(w, out)
}

func (f *fixture) mark(owner, key string) {
	f.revisions[owner]++
	f.changed[key] = f.revisions[owner]
}

func (f *fixture) current(key string) bool {
	file, ok := f.files[key]
	if !ok {
		return false
	}
	for other, id := range f.files {
		if id == file && f.changed[other] > f.changed[key] {
			return false
		}
	}
	return true
}

func (f *fixture) list(w http.ResponseWriter, r *http.Request, owner string) {
	after := r.URL.Query().Get("after")
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit < 1 || limit > api.MaxResults {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	var ids []string
	for key := range f.index {
		if id, ok := strings.CutPrefix(key, owner+"/"); ok && id > after && f.current(key) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	out := api.Results{Items: []api.Record{}}
	if len(ids) > limit {
		ids = ids[:limit]
		out.Next = ids[limit-1]
	}
	for _, id := range ids {
		record := f.index[owner+"/"+id]
		out.Items = append(out.Items, record)
	}
	f.reply(w, out)
}

func (f *fixture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	body, err := io.ReadAll(io.LimitReader(r.Body, api.ChunkSize+1))
	owner := f.authenticate(r, body)
	if err != nil || owner == "" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if f.inbox != "" {
		if status := f.emailStatus(owner, r, body); status != 0 {
			w.WriteHeader(status)
			return
		}
	}
	if strings.HasPrefix(r.URL.Path, "/v2/transfers/") {
		f.transfer(w, r, owner, body)
		return
	}
	if r.Method == "GET" && r.URL.Path == "/v2/changes" {
		f.changes(w, r, owner)
		return
	}
	if r.Method == "GET" && r.URL.Path == "/v2/objects" {
		f.list(w, r, owner)
		return
	}
	id, action, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/v2/objects/"), "/")
	if !api.ValidID(id) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	key := owner + "/" + id
	record, exists := f.index[key]
	switch r.Method + " " + action {
	case "POST reserve":
		var s api.Upload
		var m api.Manifest
		if json.Unmarshal(body, &s) != nil || jsonv2.Unmarshal(s.Manifest, &m, jsonv2.RejectUnknownMembers(true)) != nil || m.ID != id || m.Owner != owner {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if m.Size < 0 || m.Size > api.MaxUpload || m.CipherSize <= m.Size || m.CipherSize-m.Size > api.MaxUploadOverhead {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		if _, pending := f.pending[key]; pending || exists {
			w.WriteHeader(http.StatusConflict)
			return
		}
		pk, err := mldsa.NewPublicKey(mldsa.MLDSA65(), m.Signer)
		if err != nil || mldsa.Verify(pk, s.Manifest, s.Signature, &mldsa.Options{Context: api.ManifestContext}) != nil {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if s.PreviousID != "" && !f.current(owner+"/"+s.PreviousID) {
			w.WriteHeader(http.StatusConflict)
			return
		}
		f.pending[key] = s
		w.WriteHeader(204)
	case "POST commit":
		var s api.Upload
		if json.Unmarshal(body, &s) != nil || !bytes.Equal(s.Manifest, f.pending[key].Manifest) ||
			!bytes.Equal(s.Signature, f.pending[key].Signature) || f.content[key] == nil || exists ||
			s.PreviousID != f.pending[key].PreviousID || s.PreviousID != "" && !f.current(owner+"/"+s.PreviousID) {
			w.WriteHeader(http.StatusConflict)
			return
		}
		var m api.Manifest
		digest := sha256.Sum256(f.content[key])
		if json.Unmarshal(s.Manifest, &m) != nil || !bytes.Equal(m.Digest, digest[:]) {
			w.WriteHeader(409)
			return
		}
		f.files[key] = key
		if s.PreviousID != "" {
			f.files[key] = f.files[owner+"/"+s.PreviousID]
		}
		record = api.Record{Signed: s.Signed, CreatedAt: time.Now().UTC()}
		f.index[key] = record
		f.mark(owner, key)
		delete(f.pending, key)
		w.WriteHeader(http.StatusCreated)
		f.reply(w, record)
	default:
		if !exists {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		switch r.Method + " " + action {
		case "GET ":
			f.reply(w, record)

		case "DELETE ":
			delete(f.index, key)
			delete(f.files, key)
			f.mark(owner, key)
			delete(f.content, key)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}
}
