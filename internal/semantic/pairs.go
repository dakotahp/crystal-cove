package semantic

import (
	"cmp"
	"container/heap"
	"context"
	"slices"
)

// copyCloseness is the closeness of two whole notes above which they count
// as copies of one another. In the one vault it was measured on, all 40 pairs
// above it shared most of their text, and none of the 31 pairs within 0.02
// below it did: those were notes of one kind, such as daily notes. An edited
// version can score less, and then counts as a pair to link.
const copyCloseness = 0.98

const (
	// maxPairs is how many pairs a list holds. Closeness says little past
	// the nearest ones.
	maxPairs = 200
	// rescorePairs is how many pairs ranked on short vectors are ranked
	// again on full ones.
	rescorePairs = 1000
)

// PairKind is what a list of note pairs is for.
type PairKind string

const (
	// PairLinks lists notes close in meaning that no link connects.
	PairLinks PairKind = "links"
	// PairCopies lists notes that say nearly the same thing.
	PairCopies PairKind = "copies"
)

// NotePair names two notes, A before B in path order.
type NotePair struct{ A, B string }

// NewNotePair puts two paths in order, so a pair has one name.
func NewNotePair(a, b string) NotePair {
	if b < a {
		a, b = b, a
	}
	return NotePair{A: a, B: b}
}

// PairSide is one note of a pair and its section that matched.
type PairSide struct {
	Path        string
	HeadingPath []string
	Text        string
}

// Pair is two notes close in meaning, A before B in path order.
type Pair struct {
	A, B   PairSide
	Linked bool
}

// PairQuery selects the pairs a scan returns.
type PairQuery struct {
	Kind PairKind
	// Scope names what Include selects, so equal scopes share a list.
	Scope   string
	Include func(a, b string) bool
	// Linked holds the pairs where either note links to the other.
	Linked map[NotePair]bool
}

// noteSpan is one note's run of entries, entries[start:end].
type noteSpan struct {
	path       string
	start, end int
	// whole is the sum of the note's section vectors, unit length.
	whole []float32
}

func noteSpans(entries []entry) []noteSpan {
	var spans []noteSpan
	for i, e := range entries {
		if n := len(spans); n > 0 && spans[n-1].path == e.path {
			spans[n-1].end = i + 1
			for d, x := range e.vec {
				spans[n-1].whole[d] += x
			}
			continue
		}
		spans = append(spans, noteSpan{path: e.path, start: i, end: i + 1, whole: slices.Clone(e.vec)})
	}
	for _, s := range spans {
		_ = normalize(s.whole)
	}
	return spans
}

type scoredPair struct {
	notes NotePair
	a, b  int
	score float32
}

func byCloseness(x, y scoredPair) int {
	return cmp.Or(
		cmp.Compare(y.score, x.score),
		cmp.Compare(x.notes.A, y.notes.A),
		cmp.Compare(x.notes.B, y.notes.B),
	)
}

// closestPairs keeps the best limit pairs, with the worst of them on top.
type closestPairs struct {
	pairs []scoredPair
	limit int
}

func (c *closestPairs) Len() int           { return len(c.pairs) }
func (c *closestPairs) Less(i, j int) bool { return byCloseness(c.pairs[i], c.pairs[j]) > 0 }
func (c *closestPairs) Swap(i, j int)      { c.pairs[i], c.pairs[j] = c.pairs[j], c.pairs[i] }
func (c *closestPairs) Push(x any)         { c.pairs = append(c.pairs, x.(scoredPair)) }
func (c *closestPairs) Pop() any {
	last := c.pairs[len(c.pairs)-1]
	c.pairs = c.pairs[:len(c.pairs)-1]
	return last
}

func (c *closestPairs) accepts(p scoredPair) bool {
	return len(c.pairs) < c.limit || byCloseness(p, c.pairs[0]) < 0
}

func (c *closestPairs) add(p scoredPair) {
	heap.Push(c, p)
	if len(c.pairs) > c.limit {
		heap.Pop(c)
	}
}

// scanPairs compares every two notes and returns the closest pairs of q's
// kind, best first. Every filter runs before a pair takes a place.
func scanPairs(ctx context.Context, entries []entry, q PairQuery) ([]Pair, error) {
	vecs := make([][]float32, len(entries))
	for i, e := range entries {
		vecs[i] = e.vec
	}
	best := &closestPairs{limit: maxPairs}
	compare := func(a, b noteSpan) (scoredPair, bool) {
		p := scoredPair{notes: NewNotePair(a.path, b.path), score: dot(a.whole, b.whole)}
		return p, p.score >= copyCloseness && best.accepts(p)
	}
	if q.Kind == PairLinks {
		short := make([][]float32, len(entries))
		for i, v := range vecs {
			short[i] = groupVector(v)
		}
		best.limit = rescorePairs
		// The link and copy checks cost more than most section comparisons,
		// so only pairs close enough to take a place reach them.
		compare = func(a, b noteSpan) (scoredPair, bool) {
			p := closestSections(short, a, b)
			return p, best.accepts(p) && !q.Linked[p.notes] && dot(a.whole, b.whole) < copyCloseness
		}
	}

	spans := noteSpans(entries)
	for i, a := range spans {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for _, b := range spans[i+1:] {
			if !q.Include(a.path, b.path) {
				continue
			}
			if p, ok := compare(a, b); ok {
				best.add(p)
			}
		}
	}

	byPath := make(map[string]noteSpan, len(spans))
	for _, s := range spans {
		byPath[s.path] = s
	}
	found := best.pairs
	for i, p := range found {
		sections := closestSections(vecs, byPath[p.notes.A], byPath[p.notes.B])
		found[i].a, found[i].b = sections.a, sections.b
		if q.Kind == PairLinks {
			found[i].score = sections.score
		}
	}
	slices.SortFunc(found, byCloseness)
	found = found[:min(maxPairs, len(found))]
	pairs := make([]Pair, len(found))
	for i, p := range found {
		pairs[i] = Pair{A: pairSide(entries[p.a]), B: pairSide(entries[p.b]), Linked: q.Linked[p.notes]}
	}
	return pairs, nil
}

func closestSections(vecs [][]float32, a, b noteSpan) scoredPair {
	best := scoredPair{notes: NewNotePair(a.path, b.path), a: a.start, b: b.start, score: dot(vecs[a.start], vecs[b.start])}
	for i := a.start; i < a.end; i++ {
		for j := b.start; j < b.end; j++ {
			if score := dot(vecs[i], vecs[j]); score > best.score {
				best.a, best.b, best.score = i, j, score
			}
		}
	}
	return best
}

func pairSide(e entry) PairSide {
	return PairSide{Path: e.path, HeadingPath: e.chunk.HeadingPath, Text: e.chunk.Text}
}
