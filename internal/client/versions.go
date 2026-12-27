package client

import (
	"cmp"
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"slices"

	"blobhound/internal/api"
)

// VersionInfo lives inside the encrypted, signed metadata. Standalone and
// legacy records omit it. The first object's ID identifies the file even
// when that particular version is no longer available.
type VersionInfo struct {
	FileID     string `json:"file_id,omitempty"`
	Version    int64  `json:"version,omitempty"`
	PreviousID string `json:"previous_id,omitempty"`
}

type storedMetadata struct {
	Metadata
	VersionInfo
}

func (v *VersionInfo) normalizeVersion(id string) bool {
	if *v == (VersionInfo{}) {
		v.FileID, v.Version = id, 1
		return true
	}
	return api.ValidID(v.FileID) && api.ValidID(v.PreviousID) &&
		v.FileID != id && v.PreviousID != id && v.Version >= 2 &&
		(v.Version == 2) == (v.FileID == v.PreviousID)
}

var errStaleVersion = errors.New("file version changed, check blobhound versions before saving again")

// Update preserves omitted details and links the new ciphertext to the exact
// version the caller edited. Never guess a predecessor from a filename.
func (c *Client) Update(ctx context.Context, id string, meta Metadata, src io.Reader) (Item, error) {
	var previous Item
	if c.bucket != nil {
		// A personal bucket has no gateway to check the current version.
		history, err := c.Versions(ctx, id)
		if err != nil {
			return Item{}, err
		}
		previous = history.Items[0]
		if previous.ID != id || len(history.Items) > 1 && history.Items[1].Version == previous.Version {
			return Item{}, errStaleVersion
		}
	} else {
		var err error
		previous, err = c.Inspect(ctx, id)
		if err != nil {
			return Item{}, err
		}
	}
	if previous.Version == math.MaxInt64 {
		return Item{}, errors.New("file version limit reached")
	}
	meta.Name = cmp.Or(meta.Name, previous.Name)
	meta.Description = cmp.Or(meta.Description, previous.Description)
	meta.Project = cmp.Or(meta.Project, previous.Project)
	meta.Kind = cmp.Or(meta.Kind, previous.Kind)
	meta.Period = cmp.Or(meta.Period, previous.Period)
	meta.FileDate = cmp.Or(meta.FileDate, previous.FileDate)
	meta.Source = cmp.Or(meta.Source, previous.Source)
	if meta.Tags == nil {
		meta.Tags = previous.Tags
	}
	v := VersionInfo{FileID: previous.FileID, Version: previous.Version + 1, PreviousID: id}
	item, err := c.put(ctx, meta, v, src)
	if err == httpError(http.StatusConflict) {
		return Item{}, errStaleVersion
	}
	return item, err
}

// A sync includes every retained version. Filter before ranking so a match
// on obsolete metadata cannot bring an older version back into search.
// Concurrent personal bucket writes can tie. Keep both visible.
func currentVersions(index map[string]Item) []Item {
	latest := make(map[string]int64)
	for _, item := range index {
		latest[item.FileID] = max(latest[item.FileID], item.Version)
	}
	items := make([]Item, 0, len(latest))
	for _, item := range index {
		if item.Version == latest[item.FileID] {
			items = append(items, item)
		}
	}
	return items
}

// Versions accepts a stable file ID or any retained version's object ID.
func (c *Client) Versions(ctx context.Context, id string) (Results, error) {
	if !api.ValidID(id) {
		return Results{}, errors.New("invalid object ID")
	}
	index, err := c.searchIndex(ctx)
	if err != nil {
		return Results{}, err
	}
	if item, ok := index[id]; ok {
		id = item.FileID
	}
	var items []Item
	for _, item := range index {
		if item.FileID == id {
			items = append(items, item)
		}
	}
	if len(items) == 0 {
		return Results{}, errors.New("file unavailable or no versions remain")
	}
	slices.SortFunc(items, func(a, b Item) int {
		return cmp.Or(cmp.Compare(b.Version, a.Version), cmp.Compare(a.ID, b.ID))
	})
	return Results{Items: items}, nil
}
