package semantic

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dakotahp/crystal-cove/internal/notes"
)

const (
	evalStepsFrom  = 86
	evalStepsTo    = 100
	evalPairsAStep = 5
	evalListTop    = 20
)

// TestPairEval lists note pairs of a real vault by how close the whole notes
// are, to choose copyCloseness by reading them, then the top of each
// SimilarPairs list to judge its quality. It runs only when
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

	linked := evalLinks(t, ix)
	for _, kind := range []PairKind{PairLinks, PairCopies} {
		start := time.Now()
		pairs, _, err := ix.SimilarPairs(context.Background(), PairQuery{Kind: kind, Include: anyPair, Linked: linked})
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s: %d pairs in %s", kind, len(pairs), time.Since(start))
		for i, p := range pairs[:min(evalListTop, len(pairs))] {
			t.Logf("    %2d  %s # %s  |  %s # %s", i+1,
				p.A.Path, strings.Join(p.A.HeadingPath, " > "), p.B.Path, strings.Join(p.B.HeadingPath, " > "))
		}
	}
}

func evalLinks(t *testing.T, ix *Index) map[NotePair]bool {
	t.Helper()
	files, err := ix.vault.Files()
	if err != nil {
		t.Fatal(err)
	}
	paths, err := ix.vault.Notes()
	if err != nil {
		t.Fatal(err)
	}
	resolver := notes.NewResolver(files)
	linked := map[NotePair]bool{}
	for _, p := range paths {
		data, err := ix.vault.ReadAll(p)
		if err != nil {
			t.Fatal(err)
		}
		n, err := notes.Parse(data)
		if err != nil {
			continue
		}
		for _, link := range n.Links() {
			if target, ok := resolver.Resolve(link.Target, p); ok && target != p {
				linked[NewNotePair(p, target)] = true
			}
		}
	}
	return linked
}
