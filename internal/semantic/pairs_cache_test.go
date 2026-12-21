package semantic

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"
)

func similar(t *testing.T, ix *Index, q PairQuery) []Pair {
	t.Helper()
	if q.Include == nil {
		q.Include = anyPair
	}
	pairs, _, err := ix.SimilarPairs(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	return pairs
}

func sameList(a, b []Pair) bool { return len(a) > 0 && len(b) > 0 && &a[0] == &b[0] }

func TestPairListIsReused(t *testing.T) {
	ix := pairIndex(t, copiesAndAStranger()...)
	first := similar(t, ix, PairQuery{Kind: PairLinks})
	if !sameList(first, similar(t, ix, PairQuery{Kind: PairLinks})) {
		t.Error("an equal query scanned again")
	}
	if sameList(first, similar(t, ix, PairQuery{Kind: PairCopies})) {
		t.Error("copies got the list of links")
	}
	if sameList(first, similar(t, ix, PairQuery{Kind: PairLinks, Scope: "+Plans"})) {
		t.Error("another scope got the same list")
	}
	linked := similar(t, ix, PairQuery{Kind: PairLinks, Linked: map[NotePair]bool{NewNotePair("B.md", "D.md"): true}})
	if want := []string{"C.md|D.md", "A.md|D.md"}; !slices.Equal(names(linked), want) {
		t.Errorf("links after a new link = %q, want %q", names(linked), want)
	}
}

func TestPairListIsReusedWithManyLinks(t *testing.T) {
	ix := pairIndex(t, copiesAndAStranger()...)
	query := func() PairQuery {
		linked := map[NotePair]bool{}
		for i := range 20 {
			linked[NewNotePair("Hub.md", fmt.Sprintf("N%02d.md", i))] = true
		}
		return PairQuery{Kind: PairLinks, Linked: linked}
	}
	first := similar(t, ix, query())
	for range 5 {
		if !sameList(first, similar(t, ix, query())) {
			t.Fatal("the same links scanned again")
		}
	}
}

func TestPairListFollowsTheIndex(t *testing.T) {
	ix := pairIndex(t, copiesAndAStranger()...)
	similar(t, ix, PairQuery{Kind: PairLinks})
	ix.entries = copiesAndAStranger()[:3]
	if got := similar(t, ix, PairQuery{Kind: PairLinks}); len(got) != 0 {
		t.Errorf("links = %q after their note left the index", names(got))
	}
}

func TestPairListExpiresAfterLastUse(t *testing.T) {
	ix := pairIndex(t, copiesAndAStranger()...)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	ix.now = func() time.Time { return now }
	first := similar(t, ix, PairQuery{Kind: PairLinks})
	for range 2 {
		now = now.Add(29 * time.Minute)
		if !sameList(first, similar(t, ix, PairQuery{Kind: PairLinks})) {
			t.Fatal("a list in use expired")
		}
	}
	now = now.Add(30 * time.Minute)
	if sameList(first, similar(t, ix, PairQuery{Kind: PairLinks})) {
		t.Error("an unused list outlived its time")
	}
}

func TestPairListsAreBounded(t *testing.T) {
	ix := pairIndex(t, copiesAndAStranger()...)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	ix.now = func() time.Time { return now }
	first := similar(t, ix, PairQuery{Kind: PairLinks, Scope: "0"})
	for i := 1; i <= maxPairLists; i++ {
		now = now.Add(time.Second)
		similar(t, ix, PairQuery{Kind: PairLinks, Scope: fmt.Sprint(i)})
	}
	if n := len(ix.pairs.lists); n != maxPairLists {
		t.Errorf("%d lists kept, want %d", n, maxPairLists)
	}
	if sameList(first, similar(t, ix, PairQuery{Kind: PairLinks, Scope: "0"})) {
		t.Error("the least recently used list was kept")
	}
}

func TestCallersShareOneScan(t *testing.T) {
	ix := pairIndex(t, copiesAndAStranger()...)
	lists := make([][]Pair, 8)
	var wg sync.WaitGroup
	for i := range lists {
		wg.Go(func() {
			lists[i], _, _ = ix.SimilarPairs(context.Background(), PairQuery{Kind: PairLinks, Include: anyPair})
		})
	}
	wg.Wait()
	for i, l := range lists {
		if !sameList(lists[0], l) {
			t.Errorf("caller %d got its own scan", i)
		}
	}
}

func TestWaitingCallerCanGiveUp(t *testing.T) {
	ix := pairIndex(t, copiesAndAStranger()...)
	q := PairQuery{Kind: PairLinks, Include: anyPair}
	ix.pairs.gate <- struct{}{}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, _, err := ix.SimilarPairs(ctx, q); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("waiting caller: err = %v, want context.DeadlineExceeded", err)
	}
	<-ix.pairs.gate

	cancelled, stop := context.WithCancel(context.Background())
	stop()
	if _, _, err := ix.SimilarPairs(cancelled, q); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled caller: err = %v, want context.Canceled", err)
	}
	if got := similar(t, ix, q); len(got) != 3 {
		t.Errorf("next caller got %d pairs, want 3", len(got))
	}
}
