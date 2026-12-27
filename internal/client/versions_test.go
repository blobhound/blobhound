package client

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"blobhound/internal/testapi"
	"blobhound/internal/vault"
	"github.com/google/go-cmp/cmp"
)

func TestVersionHistory(t *testing.T) {
	cfg := testConfig(testapi.New(t))
	cfg.CacheDir = t.TempDir()
	testVersions(t, cfg)
}

func testVersions(t *testing.T, cfg Config) {
	t.Helper()
	ctx := t.Context()
	id, err := vault.Generate()
	if err != nil {
		t.Fatal(err)
	}
	writer, err := New(cfg, id)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := New(cfg, id)
	if err != nil {
		t.Fatal(err)
	}
	meta := Metadata{Name: "draft.txt", Description: "original", Project: "Atlas", Tags: []string{"draft"}}
	first, err := writer.Put(ctx, meta, strings.NewReader("one"))
	if err != nil || first.FileID != first.ID || first.Version != 1 || first.PreviousID != "" {
		t.Fatal("expected standalone version one", err)
	}
	search := func(query string, want ...string) {
		t.Helper()
		hits, err := reader.Search(ctx, SearchOptions{Query: query, KeywordOnly: true})
		if err != nil || len(hits.Items) != len(want) {
			t.Fatalf("unexpected search results for %q: %+v %v", query, hits, err)
		}
		for i, item := range hits.Items {
			if item.ID != want[i] {
				t.Fatal("search returned wrong version")
			}
		}
	}
	search("original", first.ID)
	second, err := writer.Update(ctx, first.ID, Metadata{Description: "revised"}, strings.NewReader("two"))
	meta.Description = "revised"
	if err != nil || second.Version != 2 || second.ID == first.ID || second.PreviousID != first.ID ||
		second.FileID != first.ID || !cmp.Equal(second.Metadata, meta) {
		t.Fatalf("bad version or inherited metadata: %+v %v", second, err)
	}
	search("original")
	search("revised", second.ID)
	if _, err := writer.Update(ctx, first.ID, Metadata{}, strings.NewReader("stale")); !errors.Is(err, errStaleVersion) {
		t.Fatal("accepted stale update", err)
	}
	unrelated, err := writer.Put(ctx, Metadata{Name: first.Name}, strings.NewReader("unrelated"))
	if err != nil || unrelated.FileID == first.ID {
		t.Fatal("combined unrelated same-name files", err)
	}
	third, err := writer.Update(ctx, second.ID, Metadata{Name: "renamed.txt", Tags: []string{"final"}}, strings.NewReader("three"))
	if err != nil || third.Version != 3 || third.PreviousID != second.ID || third.FileID != first.ID {
		t.Fatal("lost file history", err)
	}
	for _, version := range []string{first.ID, second.ID, third.ID} {
		history, err := reader.Versions(ctx, version)
		if err != nil || !cmp.Equal(history.Items, []Item{third, second, first}) {
			t.Fatalf("bad version order: %+v %v", history, err)
		}
	}
	p, err := reader.List(ctx, 1, "")
	if err != nil || len(p.Items) != 1 || p.Items[0].ID != min(unrelated.ID, third.ID) || p.Next != p.Items[0].ID {
		t.Fatal("bad first page", err)
	}
	p, err = reader.List(ctx, 1, p.Next)
	if err != nil || len(p.Items) != 1 || p.Items[0].ID != max(unrelated.ID, third.ID) || p.Next != "" {
		t.Fatal("bad last page", err)
	}
	for id, want := range map[string]string{first.ID: "one", second.ID: "two", third.ID: "three"} {
		got, err := getBytes(ctx, reader, id)
		if err != nil || !bytes.Equal(got, []byte(want)) {
			t.Fatal("wrong bytes for version", err)
		}
	}
	if err := writer.Delete(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	history, err := reader.Versions(ctx, first.FileID)
	if err != nil || !cmp.Equal(history.Items, []Item{third, second}) {
		t.Fatal("history inaccessible after removing original", err)
	}
	if err := writer.Delete(ctx, third.ID); err != nil {
		t.Fatal(err)
	}
	search("revised", second.ID)
	for _, id := range []string{second.ID, unrelated.ID} {
		if err := writer.Delete(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := reader.Versions(ctx, first.FileID); err == nil {
		t.Fatal("kept deleted versions in cache")
	}
}

func TestInvalidVersionInfo(t *testing.T) {
	id, other := testObject, strings.Repeat("e", 32)
	for _, v := range []VersionInfo{
		{Version: 2},
		{FileID: id, Version: 2, PreviousID: id},
		{FileID: other, Version: 2, PreviousID: "../bad"},
		{FileID: other, Version: 3, PreviousID: other},
		{FileID: other, Version: 1, PreviousID: other},
	} {
		if v.normalizeVersion(id) {
			t.Fatal("accepted malformed history")
		}
	}
}

func TestConcurrentBucketVersionsStayVisible(t *testing.T) {
	fileID := testObject
	index := map[string]Item{fileID: {ID: fileID, VersionInfo: VersionInfo{FileID: fileID, Version: 1}}}
	for _, id := range []string{strings.Repeat("e", 32), strings.Repeat("f", 32)} {
		index[id] = Item{ID: id, VersionInfo: VersionInfo{FileID: fileID, Version: 2, PreviousID: fileID}}
	}
	if got := currentVersions(index); len(got) != 2 {
		t.Fatal("hid a concurrent bucket update")
	}
}

func TestInvalidVersionIDs(t *testing.T) {
	c := testClient(t)
	for _, id := range []string{"", "../file", strings.Repeat("f", 31)} {
		if _, err := c.Versions(t.Context(), id); err == nil {
			t.Fatal("invalid history ID")
		}
		if _, err := c.Update(t.Context(), id, Metadata{}, nil); err == nil {
			t.Fatal("invalid update ID")
		}
	}
	if _, err := c.Update(t.Context(), testObject, Metadata{}, nil); err == nil {
		t.Fatal("unknown update ID")
	}
	if _, err := c.Versions(t.Context(), testObject); err == nil {
		t.Fatal("unknown history ID")
	}
}
