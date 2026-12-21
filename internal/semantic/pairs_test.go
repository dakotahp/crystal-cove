package semantic

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"reflect"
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

func anyPair(string, string) bool { return true }

func names(pairs []Pair) []string {
	out := make([]string, len(pairs))
	for i, p := range pairs {
		out[i] = p.A.Path + "|" + p.B.Path
	}
	return out
}

func scan(t *testing.T, entries []entry, q PairQuery) []Pair {
	t.Helper()
	if q.Include == nil {
		q.Include = anyPair
	}
	pairs, err := scanPairs(context.Background(), entries, q)
	if err != nil {
		t.Fatal(err)
	}
	return pairs
}

// copiesAndAStranger holds three copies, A, B and C, and an unrelated note D.
func copiesAndAStranger() []entry {
	return []entry{
		section("A.md", "One", at(0)),
		section("B.md", "Two", at(3)),
		section("C.md", "Three", at(10)),
		section("D.md", "Four", at(90)),
	}
}

func TestLinksRankByClosestSections(t *testing.T) {
	pairs := scan(t, []entry{
		section("Far.md", "Money", at(150)),
		section("Long.md", "Intro", at(0)),
		section("Long.md", "Soil", at(90)),
		section("Near.md", "Beds", at(95)),
	}, PairQuery{Kind: PairLinks})
	if want := []string{"Long.md|Near.md", "Far.md|Near.md", "Far.md|Long.md"}; !slices.Equal(names(pairs), want) {
		t.Fatalf("links = %q, want %q", names(pairs), want)
	}
	want := Pair{
		A: PairSide{Path: "Long.md", HeadingPath: []string{"Soil"}, Text: "Soil text"},
		B: PairSide{Path: "Near.md", HeadingPath: []string{"Beds"}, Text: "Beds text"},
	}
	if !reflect.DeepEqual(pairs[0], want) {
		t.Errorf("closest pair = %+v, want %+v", pairs[0], want)
	}
}

func TestCopiesAndLinksDoNotOverlap(t *testing.T) {
	linked := map[NotePair]bool{NewNotePair("B.md", "A.md"): true}

	copies := scan(t, copiesAndAStranger(), PairQuery{Kind: PairCopies, Linked: linked})
	if want := []string{"A.md|B.md", "B.md|C.md", "A.md|C.md"}; !slices.Equal(names(copies), want) {
		t.Fatalf("copies = %q, want %q", names(copies), want)
	}
	if !copies[0].Linked || copies[1].Linked || copies[2].Linked {
		t.Errorf("copies = %+v, want only the first linked", copies)
	}
	if copies[0].A.Text != "One text" || copies[0].B.Text != "Two text" {
		t.Errorf("sections of the closest copies = %+v", copies[0])
	}

	links := scan(t, copiesAndAStranger(), PairQuery{Kind: PairLinks, Linked: linked})
	if want := []string{"C.md|D.md", "B.md|D.md", "A.md|D.md"}; !slices.Equal(names(links), want) {
		t.Fatalf("links = %q, want %q", names(links), want)
	}
	for _, p := range links {
		if p.Linked {
			t.Errorf("links holds a linked pair: %+v", p)
		}
	}
}

func TestRelatedNotesAreNotCopies(t *testing.T) {
	entries := []entry{section("June.md", "Log", at(0)), section("May.md", "Log", at(15))}
	if got := scan(t, entries, PairQuery{Kind: PairCopies}); len(got) != 0 {
		t.Errorf("copies = %q, want none", names(got))
	}
	if got := scan(t, entries, PairQuery{Kind: PairLinks}); len(got) != 1 {
		t.Errorf("links = %q, want the pair", names(got))
	}
}

func TestPairFiltersRunBeforeTheCap(t *testing.T) {
	var entries []entry
	linked := map[NotePair]bool{}
	for i := range 50 {
		entries = append(entries, section(fmt.Sprintf("N%02d.md", i), "Same", at(0)))
		for j := range i {
			linked[NewNotePair(fmt.Sprintf("N%02d.md", i), fmt.Sprintf("N%02d.md", j))] = true
		}
	}
	entries = append(entries, section("X.md", "Ex", at(40)), section("Y.md", "Why", at(75)))
	got := names(scan(t, entries, PairQuery{Kind: PairLinks, Linked: linked}))
	if len(got) != 101 || !slices.Contains(got, "X.md|Y.md") {
		t.Errorf("got %d links, want 101 with X.md|Y.md: linked pairs took their places", len(got))
	}
}

func TestPairScopeIsAppliedToBothNotes(t *testing.T) {
	for _, kind := range []PairKind{PairLinks, PairCopies} {
		pairs := scan(t, copiesAndAStranger(), PairQuery{Kind: kind, Include: func(a, b string) bool {
			return a != "A.md" && b != "A.md"
		}})
		if len(pairs) == 0 {
			t.Errorf("%s is empty", kind)
		}
		for _, p := range pairs {
			if p.A.Path == "A.md" || p.B.Path == "A.md" {
				t.Errorf("%s holds a pair out of scope: %+v", kind, p)
			}
		}
	}
}

func TestPairListIsCappedInPathOrder(t *testing.T) {
	var entries []entry
	for i := range 30 {
		entries = append(entries, section(fmt.Sprintf("N%02d.md", i), "Same", at(0)))
	}
	got := names(scan(t, entries, PairQuery{Kind: PairCopies}))
	if len(got) != 200 || got[0] != "N00.md|N01.md" {
		t.Errorf("got %d copies starting %q, want 200 starting N00.md|N01.md", len(got), got[:1])
	}
	if again := names(scan(t, entries, PairQuery{Kind: PairCopies})); !slices.Equal(got, again) {
		t.Error("two scans of the same notes differ")
	}
}

func TestCloserPairTakesAPlaceInAFullList(t *testing.T) {
	var entries []entry
	for i := range 30 {
		entries = append(entries, section(fmt.Sprintf("N%02d.md", i), "Spread", at(float64(i)/2)))
	}
	entries = append(entries, section("Z1.md", "Same", at(200)), section("Z2.md", "Same", at(200)))
	got := names(scan(t, entries, PairQuery{Kind: PairCopies}))
	if len(got) != 200 || got[0] != "Z1.md|Z2.md" || slices.Contains(got, "N00.md|N29.md") {
		t.Errorf("got %d copies starting %q, want 200 starting Z1.md|Z2.md, without the farthest pair", len(got), got[:1])
	}
}

// wide returns a vector whose first groupDims numbers hold one angle and
// whose rest holds another.
func wide(head, tail float64) []float32 {
	v := make([]float32, 2*groupDims)
	copy(v, at(head))
	copy(v[groupDims:], at(tail))
	_ = normalize(v)
	return v
}

func TestCopiesShowTheirClosestSections(t *testing.T) {
	pairs := scan(t, []entry{
		section("A.md", "Shared", at(0)),
		section("A.md", "Own", at(60)),
		section("B.md", "Other", at(62)),
		section("B.md", "Shared too", at(0)),
	}, PairQuery{Kind: PairCopies})
	if len(pairs) != 1 || pairs[0].A.HeadingPath[0] != "Shared" || pairs[0].B.HeadingPath[0] != "Shared too" {
		t.Errorf("copies = %+v, want the two shared sections", pairs)
	}
}

func TestLinksShowTheSectionsClosestOnFullVectors(t *testing.T) {
	pairs := scan(t, []entry{
		section("P.md", "Close on short vectors", wide(0, 90)),
		section("P.md", "Close on full vectors", wide(20, 0)),
		section("Q.md", "Only", wide(0, 0)),
	}, PairQuery{Kind: PairLinks})
	if len(pairs) != 1 || pairs[0].A.HeadingPath[0] != "Close on full vectors" {
		t.Errorf("links = %+v, want the section closest on full vectors", pairs)
	}
}

func TestPairsAreRankedOnFullVectors(t *testing.T) {
	got := names(scan(t, []entry{
		section("P1.md", "a", wide(0, 0)),
		section("P2.md", "b", wide(0, 60)),
		section("Q1.md", "c", wide(90, 180)),
		section("Q2.md", "d", wide(130, 180)),
	}, PairQuery{Kind: PairLinks}))
	if len(got) != 6 || got[0] != "Q1.md|Q2.md" {
		t.Errorf("links = %q, want Q1.md|Q2.md first", got)
	}
}

func TestPairScanStopsWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := scanPairs(ctx, copiesAndAStranger(), PairQuery{Kind: PairLinks, Include: anyPair}); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}
