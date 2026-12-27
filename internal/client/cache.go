package client

import (
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"blobhound/internal/api"
)

// Only verified file details are cached. Derive embeddings again in memory
// so model updates require no cache migration. Never cache queries or scores.
type snapshot struct {
	Revision int64           `json:"revision"`
	Items    map[string]Item `json:"items"`
}

const maxCacheSize = api.MaxObjects * (api.MaxMetadata + 1024)

func (c *Client) cachePath() string {
	if c.cacheDir == "" {
		return ""
	}
	backend := "gateway"
	if c.bucket != nil {
		backend = "s3"
	}
	scope := sha256.Sum256([]byte(c.base + "\n" + backend + "\n" + c.id.Owner()))
	return filepath.Join(c.cacheDir, fmt.Sprintf("search-v2-%x.bin", scope))
}

func (c *Client) loadSnapshot(path string) snapshot {
	empty := snapshot{Items: make(map[string]Item)}
	if path == "" {
		return empty
	}
	info, err := os.Lstat(path) // #nosec G703 -- fixed cache filename under the user's cache directory
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > maxCacheSize {
		return empty
	}
	f, err := os.Open(path) // #nosec G304 G703 -- authenticated local cache, checked before reading
	if err != nil {
		return empty
	}
	defer func() { _ = f.Close() }()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return empty
	}
	data, err := io.ReadAll(io.LimitReader(f, maxCacheSize+1))
	if err != nil || len(data) > maxCacheSize {
		return empty
	}
	aead, err := c.id.CacheCipher(filepath.Base(path))
	if err != nil {
		return empty
	}
	plain, err := aead.Open(data[:0], nil, data, nil)
	if err != nil {
		return empty
	}
	defer clear(plain)
	var s snapshot
	if json.Unmarshal(plain, &s, json.RejectUnknownMembers(true)) != nil || s.Revision <= 0 || s.Items == nil || len(s.Items) > api.MaxObjects {
		return empty
	}
	return s
}

// Cache failures are harmless. Atomic replacement leaves concurrent readers
// with a complete snapshot, and older revisions always catch up on next use.
func (c *Client) saveSnapshot(path string, s snapshot) {
	if path == "" || os.MkdirAll(c.cacheDir, 0700) != nil {
		return
	}
	aead, err := c.id.CacheCipher(filepath.Base(path))
	if err != nil {
		return
	}
	plain, err := json.Marshal(s)
	if err != nil {
		return
	}
	defer clear(plain)
	if len(plain)+aead.Overhead() > maxCacheSize {
		return
	}
	sealed := aead.Seal(nil, nil, plain, nil) // #nosec G407 -- NewGCMWithRandomNonce generates and prepends its own nonce
	f, err := os.CreateTemp(c.cacheDir, ".search-*")
	if err != nil {
		return
	}
	defer func() { _ = os.Remove(f.Name()) }()
	_, err = f.Write(sealed)
	if closeErr := f.Close(); err == nil && closeErr == nil {
		_ = os.Rename(f.Name(), path) // #nosec G703 -- same cache directory, generated filename
	}
}

var errChanges = errors.New("invalid search synchronization response")

func (c *Client) applyChanges(s *snapshot, page api.Changes) error {
	if page.Changes == nil || len(page.Changes) > api.MaxResults || page.More && len(page.Changes) != api.MaxResults {
		return errChanges
	}
	for _, ch := range page.Changes {
		if ch.Revision <= s.Revision || !api.ValidID(ch.ID) || ch.Deleted != (ch.Record == nil) {
			return errChanges
		}
		if ch.Deleted {
			delete(s.Items, ch.ID)
		} else {
			item, _, err := c.open(*ch.Record)
			if err != nil {
				return err
			}
			if item.ID != ch.ID {
				return errChanges
			}
			s.Items[item.ID] = item
			if len(s.Items) > api.MaxObjects {
				return errChanges
			}
		}
		s.Revision = ch.Revision
	}
	return nil
}

// A new search always contacts the service. A failed sync must never return
// stale hits or advance the saved cursor past a missing or invalid change.
func (c *Client) searchIndex(ctx context.Context) (map[string]Item, error) {
	path := c.cachePath()
	s := c.loadSnapshot(path)
	if c.bucket != nil {
		// S3 has no change feed. Re-list immutable IDs on every search and
		// reuse verified metadata only for IDs still present in this bucket.
		index, err := c.s3Index(ctx, s.Items)
		if err == nil {
			c.saveSnapshot(path, snapshot{Revision: 1, Items: index})
		}
		return index, err
	}
	start := s.Revision
	for {
		var page api.Changes
		target := "/changes"
		if s.Revision > 0 {
			target = fmt.Sprintf("/changes?after=%d", s.Revision)
		}
		err := c.request(ctx, http.MethodGet, target, nil, &page, http.StatusOK, api.MaxResults*api.MaxRecord+1024)
		if err == httpError(http.StatusConflict) && start > 0 && s.Revision == start {
			// The service restored an earlier database snapshot.
			s = snapshot{Items: make(map[string]Item)}
			start = 0
			continue
		}
		if err != nil {
			return nil, err
		}
		if err = c.applyChanges(&s, page); err != nil {
			return nil, err
		}
		if !page.More {
			if s.Revision != start {
				c.saveSnapshot(path, s)
			}
			return s.Items, nil
		}
	}
}

func (c *Client) s3Index(ctx context.Context, cached map[string]Item) (map[string]Item, error) {
	index := make(map[string]Item)
	for after := ""; ; {
		page, err := c.s3List(ctx, api.MaxResults, after, cached)
		if err != nil {
			return nil, err
		}
		for _, item := range page.Items {
			index[item.ID] = item
		}
		if len(index) > api.MaxObjects {
			return nil, errChanges
		}
		if page.Next == "" {
			return index, nil
		}
		after = page.Next
	}
}
