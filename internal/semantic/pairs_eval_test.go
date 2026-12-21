package semantic

import (
	"cmp"
	"slices"
	"testing"
)

const (
	evalStepsFrom  = 86
	evalStepsTo    = 100
	evalPairsAStep = 5
)

// TestPairEval lists note pairs of a real vault by how close the whole notes
// are, to choose copyCloseness by reading them. It runs only when
// CRYSTAL_COVE_EVAL names an eval file; its queries are not used.
func TestPairEval(t *testing.T) {
	_, ix := loadEval(t)
	entries, _ := ix.snapshot()
	type scored struct {
		a, b  string
		score float32
	}
	steps := make([][]scored, evalStepsTo)
	spans := noteSpans(entries)
	for i, a := range spans {
		for _, b := range spans[i+1:] {
			score := dot(a.whole, b.whole)
			if step := min(int(score*evalStepsTo), evalStepsTo-1); step >= evalStepsFrom {
				steps[step] = append(steps[step], scored{a.path, b.path, score})
			}
		}
	}
	t.Logf("%d notes, %d sections", len(spans), len(entries))
	for step := evalStepsTo - 1; step >= evalStepsFrom; step-- {
		pairs := steps[step]
		slices.SortFunc(pairs, func(x, y scored) int { return cmp.Compare(y.score, x.score) })
		t.Logf("0.%d: %d pairs", step, len(pairs))
		shown := min(evalPairsAStep, len(pairs))
		for i := range shown {
			p := pairs[i*len(pairs)/shown]
			t.Logf("    %.3f  %s  |  %s", p.score, p.a, p.b)
		}
	}
}
