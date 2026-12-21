package semantic

import (
	"math"
	"path/filepath"
	"slices"
	"testing"

	"github.com/dakotahp/crystal-cove/internal/vault"
)

// at returns the unit vector at an angle, so tests can state closeness in
// degrees.
func at(deg float64) []float32 {
	r := deg * math.Pi / 180
	return []float32{float32(math.Cos(r)), float32(math.Sin(r))}
}

func section(path, heading string, vec []float32) entry {
	return entry{path: path, chunk: Chunk{HeadingPath: []string{heading}, Text: heading + " text"}, vec: vec}
}

func pairIndex(t *testing.T, entries ...entry) *Index {
	t.Helper()
	ix := NewIndex(vault.New("test", t.TempDir()), &fakeEmbedder{}, filepath.Join(t.TempDir(), "index.gob"), quietLog())
	ix.entries = entries
	ix.status = Status{Complete: true}
	return ix
}

func TestNoteSpansGroupSectionsByNote(t *testing.T) {
	entries := []entry{
		section("Long.md", "Intro", at(0)),
		section("Long.md", "Soil", at(90)),
		section("Short.md", "Beds", at(0)),
	}
	spans := noteSpans(entries)
	if len(spans) != 2 {
		t.Fatalf("got %d spans, want 2", len(spans))
	}
	if s := spans[0]; s.path != "Long.md" || s.start != 0 || s.end != 2 || dot(s.whole, at(45)) < 0.999 {
		t.Errorf("first span = %+v", s)
	}
	if s := spans[1]; s.path != "Short.md" || s.start != 2 || s.end != 3 || dot(s.whole, at(0)) < 0.999 {
		t.Errorf("second span = %+v", s)
	}
	if !slices.Equal(entries[0].vec, at(0)) || !slices.Equal(entries[2].vec, at(0)) {
		t.Error("noteSpans changed the index's vectors")
	}
}
