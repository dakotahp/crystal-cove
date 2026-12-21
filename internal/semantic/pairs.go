package semantic

import "slices"

// copyCloseness is the closeness of two whole notes above which they count
// as copies of one another.
const copyCloseness = 0.92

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
