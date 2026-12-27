package embedding

import (
	"math"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestDescriptionRetrieval(t *testing.T) {
	// Only the supplied description distinguishes the documents.
	p := Potion{}
	q := p.Query("flights and hotels")
	if q.Model != Model || len(q.Embedding) != Dimensions {
		t.Fatal("unexpected query vector")
	}
	score := func(text string) float64 {
		v := p.Document("file.txt", text, nil)
		score, ok := Cosine(v, q)
		if !ok {
			t.Fatal("expected compatible vectors")
		}
		return score
	}
	if score("Airfare, lodging, taxi") <= score("Sourdough bread, yeast, flour") {
		t.Error("expected semantic match from description")
	}
}

func TestCosineRequiresCompatibleVectors(t *testing.T) {
	p := Potion{}
	q := p.Query("hotels")
	for _, bad := range []Vector{
		{Model: "other", Embedding: q.Embedding},
		{Model: Model, Embedding: q.Embedding[:1]},
		{Model: Model, Embedding: make([]float32, Dimensions)},
		{Model: Model, Embedding: append([]float32{math.MaxFloat32}, q.Embedding[1:]...)},
		{Model: Model, Embedding: append([]float32{float32(math.NaN())}, q.Embedding[1:]...)},
	} {
		if _, ok := Cosine(q, bad); ok {
			t.Error("scored incompatible or empty vector")
		}
	}
}

func TestUnknownInput(t *testing.T) {
	p := Potion{}
	if !cmp.Equal(p.Document("📦", "", nil), p.Query("file")) || p.Query("  ").Embedding != nil {
		t.Fatal("unexpected embedding fallback")
	}
}

func BenchmarkDocument(b *testing.B) {
	p := Potion{}
	for b.Loop() {
		p.Document("flights.csv", "Atlas travel expenses", []string{"lodging"})
	}
}
