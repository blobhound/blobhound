// Package embedding implements local static embeddings using a quantized
// Minish Lab Potion model. See scripts/model.py for provenance and format.
package embedding

import (
	_ "embed"
	"encoding/binary"
	"math"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

const (
	Model      = "potion-base-2M-q8-metadata-v1"
	Dimensions = 64
)

// Backend receives only metadata and query text. Change the model ID when
// changing the model, its weights, tokenization or metadata weighting.
type Backend interface {
	Query(text string) Vector
	Document(name, description string, tags []string) Vector
}

type Potion struct{}

// Vector is computed and compared in memory on the device.
type Vector struct {
	Model     string
	Embedding []float32
}

// ValidVector checks the model, dimensions and magnitude of a local vector.
func (v Vector) ValidVector() bool {
	if v.Model != Model || len(v.Embedding) != Dimensions {
		return false
	}
	var norm float64
	for _, x := range v.Embedding {
		norm += float64(x) * float64(x)
	}
	return norm >= math.SmallestNonzeroFloat32 && norm <= math.MaxFloat32
}

// Cosine compares compatible, nonempty document and query vectors.
func Cosine(a, b Vector) (float64, bool) {
	if !a.ValidVector() || !b.ValidVector() {
		return 0, false
	}
	var dot, aa, bb float64
	for i, v := range a.Embedding {
		x, y := float64(v), float64(b.Embedding[i])
		dot += x * y
		aa += x * x
		bb += y * y
	}
	return min(1, max(-1, dot/math.Sqrt(aa*bb))), true
}

//go:embed vocab.txt
var vocabulary string

//go:embed potion.bin
var weights []byte

const rowSize = 4 + Dimensions

var tokens = sync.OnceValue(func() map[string][]byte {
	m := make(map[string][]byte, len(weights)/rowSize)
	for i, token := range strings.Split(strings.TrimSuffix(vocabulary, "\n"), "\n") {
		m[token] = weights[i*rowSize : (i+1)*rowSize]
	}
	return m
})

// encode uses greedy WordPiece segmentation, mean pooling and L2 normalization.
// Unknown and very long words are skipped. We ignore punctuation.
func encode(text string) []float32 {
	table := tokens()
	v := make([]float32, Dimensions)
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
	for _, word := range words {
		if len(word) > 100 {
			continue
		}
		var pieces [][]byte
		prefix := ""
		for word != "" {
			end := len(word)
			for end > 0 && table[prefix+word[:end]] == nil {
				_, size := utf8.DecodeLastRuneInString(word[:end])
				end -= size
			}
			if end == 0 {
				pieces = nil
				break
			}
			pieces = append(pieces, table[prefix+word[:end]])
			prefix, word = "##", word[end:]
		}
		for _, row := range pieces {
			scale := math.Float32frombits(binary.LittleEndian.Uint32(row))
			for i, b := range row[4:] {
				v[i] += scale * float32(int8(b)) // #nosec G115 -- model rows store signed two's-complement bytes
			}
		}
	}
	// Dividing by the token count has no effect after normalization.
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	if sum == 0 {
		return nil
	}
	for i := range v {
		v[i] /= float32(math.Sqrt(sum))
	}
	return v
}

func (Potion) Query(text string) Vector {
	return Vector{Model: Model, Embedding: encode(text)}
}

func (p Potion) Document(name, description string, tags []string) Vector {
	// Keep a concise description useful even for very long documents.
	v := make([]float32, Dimensions)
	add := func(text string, weight float32) {
		for i, x := range encode(text) {
			v[i] += x * weight
		}
	}
	add(name, 0.25)
	add(description+" "+strings.Join(tags, " "), 1.5)
	for _, x := range v {
		if x != 0 {
			return Vector{Model: Model, Embedding: v}
		}
	}
	return p.Query("file")
}
