package client

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"

	"blobhound/internal/api"
	"blobhound/internal/testapi"
	"blobhound/internal/vault"
	"github.com/google/go-cmp/cmp"
)

func testClient(t *testing.T) *Client {
	t.Helper()
	id, err := vault.Generate()
	if err != nil {
		t.Fatal(err)
	}
	c, err := New(testConfig(testapi.New(t)), id)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestPrivateMetadataSearch(t *testing.T) {
	ctx := t.Context()
	c := testClient(t)
	data := []byte("PK\x03\x04\xff\x00")
	m := Metadata{Name: "export.XLSX", Description: "Flights and hotels for the supplier visit",
		Project: "Atlas", Period: "2026-Q3", FileDate: "2026-10-04", Kind: "report",
		Source: "chat-X", Tags: []string{"travel", "Finance"}}
	want, err := c.Put(ctx, m, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	for _, other := range []Fields{
		{Project: "Atlas", Period: "2026-Q2", Kind: "report"},
		{Project: "Borealis", Period: "2026-Q3", Kind: "report"},
		{Project: "Atlas", Period: "2026-Q3", Kind: "invoice"},
	} {
		if _, err := c.Put(ctx, Metadata{Name: m.Name, Description: m.Description, Fields: other}, bytes.NewReader(data)); err != nil {
			t.Fatal(err)
		}
	}
	secret, err := c.id.KeyringSecret()
	if err != nil {
		t.Fatal(err)
	}
	restored, err := vault.FromKeyring(secret)
	clear(secret)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := New(testConfig(strings.TrimSuffix(c.base, "/v2")), restored)
	if err != nil {
		t.Fatal(err)
	}

	filter := SearchOptions{Project: "atlas", Period: "2026-q3", Kind: "Report"}
	for _, keywordOnly := range []bool{false, true} {
		filter.KeywordOnly = keywordOnly
		filter.Query = "How much did we spend on flights and hotels?"
		hits, err := reader.Search(ctx, filter)
		if err != nil || len(hits.Items) != 1 || hits.Items[0].ID != want.ID || !cmp.Equal(hits.Items[0].Metadata, m) {
			t.Fatalf("local metadata search: %+v, %v", hits, err)
		}
	}
	got, err := getBytes(ctx, reader, want.ID)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("binary content changed: %v", err)
	}

	// The reporting period, document date and upload instant are independent.
	at := want.CreatedAt.Format(time.RFC3339Nano)
	until := want.CreatedAt.Add(time.Nanosecond).Format(time.RFC3339Nano)
	for _, tc := range []struct {
		q     SearchOptions
		count int
	}{
		{SearchOptions{Tags: []string{"FINANCE", "travel"}}, 1},
		{SearchOptions{Tags: []string{"finance", "tax"}}, 0},
		{SearchOptions{Source: "chat-x"}, 0},
		{SearchOptions{Source: "chat-X"}, 1},
		{SearchOptions{FileDate: "2026-10-04"}, 1},
		{SearchOptions{FileFrom: "2026-10-04", FileTo: "2026-10-04"}, 1},
		{SearchOptions{FileTo: "2026-10-03"}, 0},
		{SearchOptions{FileFrom: "2026-10-05"}, 0},
		{SearchOptions{SavedSince: at, SavedBefore: until}, 1},
		{SearchOptions{SavedBefore: at}, 0},
		{SearchOptions{Format: ".xlsx"}, 4},
		{SearchOptions{Format: "pdf"}, 0},
		{SearchOptions{Query: "supplier"}, 4},
		{SearchOptions{Query: "unknown"}, 0},
		{SearchOptions{Query: "finance", KeywordOnly: true}, 1},
	} {
		hits, err := reader.Search(ctx, tc.q)
		if err != nil || len(hits.Items) != tc.count {
			t.Errorf("%+v: got %d items, want %d, error %v", tc.q, len(hits.Items), tc.count, err)
		}
	}
}

func TestSearchScansBeforeLimiting(t *testing.T) {
	ctx := t.Context()
	c := testClient(t)
	var newest Item
	for i := range api.MaxResults + 2 {
		m := Metadata{Name: "same.pdf", Description: "renewal", Source: fmt.Sprintf("session-%d", i)}
		item, err := c.Put(ctx, m, strings.NewReader(""))
		if err != nil {
			t.Fatal(err)
		}
		newest = item
	}
	for _, keywordOnly := range []bool{false, true} {
		q := SearchOptions{Source: newest.Source, Query: "renewal", KeywordOnly: keywordOnly, Limit: 1}
		hits, err := c.Search(ctx, q)
		if err != nil || len(hits.Items) != 1 || hits.Items[0].ID != newest.ID {
			t.Fatalf("missed the last page (keywordOnly=%v): %+v %v", keywordOnly, hits, err)
		}
	}
	hits, err := c.Search(ctx, SearchOptions{Format: "pdf", Limit: 1})
	if err != nil || len(hits.Items) != 1 || hits.Items[0].ID != newest.ID || hits.Items[0].Score != nil {
		t.Fatalf("expected latest upload without a score: %+v %v", hits, err)
	}
}

func TestDefaultLocalSemanticSearch(t *testing.T) {
	ctx := t.Context()
	c := testClient(t)
	for range 2 {
		if _, err := c.Put(ctx, Metadata{Name: "memo", Description: "travel invoices"}, strings.NewReader("")); err != nil {
			t.Fatal(err)
		}
	}
	plain, err := c.Search(ctx, SearchOptions{Query: "travel invoices", KeywordOnly: true})
	if err != nil || len(plain.Items) != 2 || *plain.Items[0].Score != 1 || *plain.Items[1].Score != 1 {
		t.Fatalf("expected equal keyword scores: %+v %v", plain, err)
	}
	both, err := c.Search(ctx, SearchOptions{Query: "travel invoices"})
	if err != nil || len(both.Items) != 2 || *both.Items[0].Score <= 1 || *both.Items[1].Score <= 1 {
		t.Fatalf("expected both matches with a vector boost: %+v %v", both, err)
	}
}

func TestUnknownModelTermStillMatches(t *testing.T) {
	ctx := t.Context()
	c := testClient(t)
	// The model skips words over 100 bytes. Metadata can include long identifiers.
	key := strings.Repeat("z", 120)
	item, err := c.Put(ctx, Metadata{Name: "notes.txt", Description: key}, strings.NewReader(""))
	if err != nil {
		t.Fatal(err)
	}
	hits, err := c.Search(ctx, SearchOptions{Query: key})
	if err != nil || len(hits.Items) != 1 || hits.Items[0].ID != item.ID {
		t.Fatalf("missed keyword outside model vocabulary: %+v %v", hits, err)
	}
}

func TestInvalidMetadata(t *testing.T) {
	ctx := t.Context()
	c := testClient(t)
	for _, f := range []Fields{
		{Kind: "my arbitrary sentence"},
		{Period: "2026-Q5"},
		{Period: "2026-13"},
		{FileDate: "2026-02-29"},
		{Tags: []string{" "}},
	} {
		if _, err := c.Put(ctx, Metadata{Name: "a", Fields: f}, strings.NewReader("")); err == nil {
			t.Errorf("accepted invalid fields %+v", f)
		}
		if _, err := c.Search(ctx, SearchOptions{Fields: f}); err == nil {
			t.Errorf("accepted invalid filter %+v", f)
		}
	}
	for _, q := range []SearchOptions{
		{}, {Query: "  "}, {Query: "the", Format: "txt"}, {Query: "ready", Limit: 101},
		{FileFrom: "2026-02-01", FileTo: "2026-01-01"},
		{FileFrom: "invalid"}, {FileTo: "invalid"}, {Query: strings.Repeat("x", api.MaxMetadata+1)},
		{SavedSince: "invalid"}, {SavedBefore: "yesterday"}, {SavedSince: "2026-12-01", SavedBefore: "2026-11-01"},
	} {
		if _, err := c.Search(ctx, q); err == nil {
			t.Errorf("accepted invalid search %+v", q)
		}
	}
}
