package client

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"

	"blobhound/internal/api"
	"blobhound/internal/embedding"
)

// All text, filters and similarity calculations stay on the device.
type SearchOptions struct {
	Fields
	Query       string `json:"query,omitempty" jsonschema:"Search filenames, descriptions and tags. Omit when filtering only."`
	Format      string `json:"format,omitempty" jsonschema:"Filename extension, for example pdf."`
	FileFrom    string `json:"file_from,omitempty" jsonschema:"Earliest document date, inclusive (YYYY-MM-DD)."`
	FileTo      string `json:"file_to,omitempty" jsonschema:"Latest document date, inclusive (YYYY-MM-DD)."`
	SavedSince  string `json:"saved_since,omitempty" jsonschema:"Inclusive UTC save date or RFC3339 timestamp."`
	SavedBefore string `json:"saved_before,omitempty" jsonschema:"Exclusive UTC save date or RFC3339 timestamp."`
	KeywordOnly bool   `json:"keyword_only,omitempty" jsonschema:"Skip semantic matching and use literal keywords."`
	Limit       int    `json:"limit,omitempty"`
}

func uploadTime(field, s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.DateOnly, s); err == nil {
		return t, nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return t, fmt.Errorf("%s must be an RFC3339 timestamp or YYYY-MM-DD", field)
	}
	return t, nil
}

func (q SearchOptions) match(item Item, since, before time.Time) bool {
	if q.Project != "" && !strings.EqualFold(q.Project, item.Project) ||
		q.Kind != "" && q.Kind != item.Kind ||
		q.Period != "" && q.Period != item.Period ||
		q.Source != "" && q.Source != item.Source ||
		q.Format != "" && !strings.EqualFold("."+q.Format, path.Ext(item.Name)) {
		return false
	}
	if q.FileDate != "" && q.FileDate != item.FileDate ||
		q.FileFrom != "" && item.FileDate < q.FileFrom ||
		q.FileTo != "" && (item.FileDate == "" || item.FileDate > q.FileTo) {
		return false
	}
	if !since.IsZero() && item.CreatedAt.Before(since) ||
		!before.IsZero() && !item.CreatedAt.Before(before) {
		return false
	}
	for _, wanted := range q.Tags {
		if !slices.ContainsFunc(item.Tags, func(tag string) bool { return strings.EqualFold(tag, wanted) }) {
			return false
		}
	}
	return true
}

func words(text string) []string {
	return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
}

func keywords(query string) map[string]bool {
	terms := make(map[string]bool)
	for _, word := range words(query) {
		switch word {
		case "a", "an", "and", "are", "can", "did", "do", "for", "from", "how", "i", "in", "is", "me", "my", "of", "on", "or", "our", "the", "to", "we", "what", "where", "which", "with":
			continue
		}
		terms[word] = true
	}
	return terms
}

// Count each query term at most once, even when it appears in several fields.
func coverage(item Item, terms map[string]bool) float64 {
	text := strings.Join([]string{item.Name, item.Project, item.Kind, item.Period, item.FileDate, item.Description, strings.Join(item.Tags, " ")}, " ")
	found := make(map[string]bool)
	for _, word := range words(text) {
		if terms[word] {
			found[word] = true
		}
	}
	return float64(len(found)) / float64(len(terms))
}

func (q *SearchOptions) normalize() error {
	if err := q.Fields.normalize(); err != nil {
		return err
	}
	if err := checkDate("file_from", q.FileFrom); err != nil {
		return err
	}
	if err := checkDate("file_to", q.FileTo); err != nil {
		return err
	}
	if q.FileFrom != "" && q.FileTo != "" && q.FileFrom > q.FileTo {
		return errors.New("file_from must not be later than file_to")
	}
	if q.Limit == 0 {
		q.Limit = 10
	}
	if q.Limit < 1 || q.Limit > api.MaxResults {
		return fmt.Errorf("limit must be 1 to %d", api.MaxResults)
	}
	q.Format = strings.TrimPrefix(strings.TrimSpace(q.Format), ".")
	if len(q.Query) > api.MaxMetadata {
		return errors.New("query exceeds 16 KiB")
	}
	if q.Query == "" && q.Project == "" && q.Kind == "" && q.Period == "" && q.FileDate == "" &&
		len(q.Tags) == 0 && q.Source == "" && q.Format == "" && q.FileFrom == "" && q.FileTo == "" &&
		q.SavedSince == "" && q.SavedBefore == "" {
		return errors.New("provide a query or at least one filter")
	}
	return nil
}

func (c *Client) Search(ctx context.Context, q SearchOptions) (Results, error) {
	if err := q.normalize(); err != nil {
		return Results{}, err
	}
	since, err := uploadTime("saved_since", q.SavedSince)
	if err != nil {
		return Results{}, err
	}
	before, err := uploadTime("saved_before", q.SavedBefore)
	if err != nil {
		return Results{}, err
	}
	if !before.IsZero() && !since.IsZero() && !since.Before(before) {
		return Results{}, errors.New("saved_since must be earlier than saved_before")
	}
	terms := keywords(q.Query)
	if len(terms) == 0 && q.Query != "" {
		return Results{}, errors.New("provide a query with searchable words")
	}
	var vector embedding.Vector
	if len(terms) > 0 && !q.KeywordOnly {
		vector = c.model.Query(q.Query)
	}
	semantic := vector.ValidVector()
	index, err := c.searchIndex(ctx)
	if err != nil {
		return Results{}, err
	}
	items := make([]Item, 0, len(index))
	for _, item := range currentVersions(index) {
		if err := ctx.Err(); err != nil {
			return Results{}, err
		}
		if !q.match(item, since, before) {
			continue
		}
		if len(terms) > 0 {
			score := coverage(item, terms)
			var similarity float64
			if semantic {
				doc := c.model.Document(item.Name, item.Description, item.Tags)
				similarity, _ = embedding.Cosine(doc, vector)
			}
			// Avoid filling results with unrelated files on a weak semantic match.
			// Keep every literal match, including terms outside the model vocabulary.
			const minSimilarity = 0.35
			if score == 0 && similarity < minSimilarity {
				continue
			}
			score += max(0, similarity)
			item.Score = &score
		}
		items = append(items, item)
	}
	slices.SortFunc(items, func(a, b Item) int {
		if len(terms) > 0 && *a.Score != *b.Score {
			return cmp.Compare(*b.Score, *a.Score)
		}
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return b.CreatedAt.Compare(a.CreatedAt)
		}
		return cmp.Compare(a.ID, b.ID)
	})
	items = items[:min(len(items), q.Limit)]

	return Results{Items: items}, nil
}
