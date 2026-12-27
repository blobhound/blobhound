// Package api defines blobhound's v2 wire format.
package api

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"time"
)

const (
	MaxUpload         int64 = 16 << 20
	MaxUploadOverhead       = 64 << 10
	ChunkSize               = 8 << 20
	MaxMetadata             = 16 << 10
	MaxSealedMetadata       = 20 << 10
	MaxRecord               = 64 << 10
	MaxResults              = 100
	MaxObjects              = 10000 // Client cache safety limit, not the hosted file quota.
	RequestContext          = "blobhound/v2/request"
	ManifestContext         = "blobhound/v2/manifest"
)

var ValidID = regexp.MustCompile("^[a-f0-9]{32}$").MatchString

// RequestMessage covers the external origin and the exact escaped request
// target. The API must check the timestamp and atomically consume the nonce.
func RequestMessage(origin, method, target, timestamp, nonce string, body []byte) []byte {
	sum := sha256.Sum256(body)
	return []byte(strings.Join([]string{origin, method, target, timestamp, nonce, hex.EncodeToString(sum[:])}, "\n"))
}

type Manifest struct {
	Version    int    `json:"version"`
	Owner      string `json:"owner"`
	ID         string `json:"id"`
	Signer     []byte `json:"signer"`
	Size       int64  `json:"size"`
	CipherSize int64  `json:"cipher_size"`
	Digest     []byte `json:"sha256"`
	Metadata   []byte `json:"metadata"`
}

// Signed preserves the exact manifest bytes across JSON implementations.
type Signed struct {
	Manifest  []byte `json:"manifest"`
	Signature []byte `json:"signature"`
}

// Upload binds an edit to a specific predecessor in both signed requests.
type Upload struct {
	Signed
	PreviousID string `json:"previous_id,omitempty"`
}

type Record struct {
	Signed
	CreatedAt time.Time `json:"created_at"`
}

type Results struct {
	Items []Record `json:"items"`
	Next  string   `json:"next,omitempty"`
}

// A change carries either a signed record or a deletion marker.
type Change struct {
	Revision int64   `json:"revision"`
	ID       string  `json:"id"`
	Deleted  bool    `json:"deleted,omitempty"`
	Record   *Record `json:"record,omitempty"`
}

type Changes struct {
	Changes []Change `json:"changes"`
	More    bool     `json:"more"`
}
