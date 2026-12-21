package semantic

import (
	"context"
	"slices"
	"strings"
	"time"
)

const maxPairLists = 16

type pairCache struct {
	// gate holds a token while one caller scans or reads lists. Unlike a
	// mutex, a caller can stop waiting for it.
	gate  chan struct{}
	lists map[string]*pairList
}

type pairList struct {
	pairs []Pair
	used  time.Time
}

// SimilarPairs returns the pairs of notes q asks for, closest first. One
// caller scans at a time, and a finished list is kept until mapTTL has passed
// since its last use. The list is shared: callers must not change it.
func (ix *Index) SimilarPairs(ctx context.Context, q PairQuery) ([]Pair, Status, error) {
	if err := ctx.Err(); err != nil {
		return nil, ix.currentStatus(), err
	}
	select {
	case ix.pairs.gate <- struct{}{}:
		defer func() { <-ix.pairs.gate }()
	case <-ctx.Done():
		return nil, ix.currentStatus(), ctx.Err()
	}
	entries, status := ix.snapshot()
	ix.pairs.expire(ix.now())
	key := buildID(q.scope(), entries)
	if l, ok := ix.pairs.lists[key]; ok {
		l.used = ix.now()
		return l.pairs, status, nil
	}
	pairs, err := scanPairs(ctx, entries, q)
	if err != nil {
		return nil, status, err
	}
	ix.pairs.lists[key] = &pairList{pairs: pairs, used: ix.now()}
	ix.pairs.evict()
	return pairs, status, nil
}

// scope names everything besides the index that decides which pairs q gets.
func (q PairQuery) scope() string {
	linked := make([]string, 0, len(q.Linked))
	for p, ok := range q.Linked {
		if ok {
			linked = append(linked, p.A+"\x1f"+p.B)
		}
	}
	slices.Sort(linked)
	return strings.Join(append([]string{"pairs", string(q.Kind), q.Scope, ""}, linked...), "\x00")
}

func (c *pairCache) expire(now time.Time) {
	for key, l := range c.lists {
		if now.Sub(l.used) >= mapTTL {
			delete(c.lists, key)
		}
	}
}

func (c *pairCache) evict() {
	for len(c.lists) > maxPairLists {
		oldest := ""
		for key, l := range c.lists {
			if oldest == "" || l.used.Before(c.lists[oldest].used) {
				oldest = key
			}
		}
		delete(c.lists, oldest)
	}
}
