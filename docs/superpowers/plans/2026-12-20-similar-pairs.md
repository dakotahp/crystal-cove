# similar_pairs Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add a read-only MCP tool that lists note pairs to connect (`links`) or to merge (`copies`) across one vault.

**Architecture:** `internal/semantic` scans all note pairs over the section vectors it already holds, applies every filter during the scan, and caches finished lists. `internal/server` supplies the live link set and folder filter, and pages the result.

**Tech Stack:** Go, the existing semantic index, modelcontextprotocol/go-sdk.

**Spec:** `docs/superpowers/specs/2026-12-20-similar-pairs-design.md` (issue #117)

## Global Constraints

- No new model, dependency or image content.
- No folder name or note convention from any one vault.
- No score in the tool output.
- At most 200 pairs per list; 1,000 pairs rescored; lists cached 30 minutes after last use, at most 16.
- `topic_map` results and its `nearCopy` constant do not change.
- Total coverage stays at 95% or more. New tests use the style already in each package, with no mocking framework.
- No comment that restates code. Comments never mention this plan or an issue number.
- Real note names and note text never go into the repo, a commit or the PR.
- Prefix Go commands with `env GOCACHE=/private/tmp/claude/gocache`. If modules are missing, run `go mod download` once outside the sandbox.
- Before each commit: the task's tests pass, and `gofmt -l .` and `go vet ./...` print nothing.
- End each commit message with the attribution line this session gives.

## Review Focus

1. A note deleted since the last index refresh (up to 5 minutes): it must not appear, or an agent that just merged a copy is sent back to it. Test in Task 5.
2. A vault with one note, or none that match: an empty `pairs` array, not `null` and not an error. Test in Task 5.
3. A note with frontmatter that does not parse: the call still works. Test in Task 5.
4. A caller that gives up while it waits for another scan: it returns at once, and later callers still work. Test in Task 4.
5. The same folder filter written another way (`Plans` and `Plans/`): same result from the same cached list. Test in Task 5.

## Files

| File | Responsibility |
|---|---|
| `internal/semantic/index.go` | faster `dot`; new `pairs` field |
| `internal/semantic/pairs.go` (new) | types, whole-note vectors, scan |
| `internal/semantic/pairs_cache.go` (new) | cache and one-scan-at-a-time gate |
| `internal/semantic/pairs_test.go`, `pairs_cache_test.go`, `pairs_eval_test.go` (new) | tests, real-vault report |
| `internal/server/pairs.go`, `pairs_test.go` (new) | tool handler, link set, pair folder rule |
| `internal/server/semantic.go`, `arguments.go` | registration, `kind` enum |

---

### Task 1: Faster dot product

**Files:**
- Modify: `internal/semantic/index.go` (`dot`)
- Test: `internal/semantic/index_test.go`

**Interfaces:**
- Produces: `func dot(a, b []float32) float32`, same signature, still uses the shorter length.

- [ ] **Step 1: Add a test and a benchmark that hold for both versions**

`TestDotMatchesAPlainSum`: for lengths 0, 1, 7, 8, 9, 64, 256 and 768, fill `a` and `b` from `rand.New(rand.NewPCG(1, 2))` with values in [-0.5, 0.5). Compare with a `float64` plain sum; allow a difference of `1e-4`. Also assert `dot([]float32{1, 2, 3}, []float32{4, 5}) == 14`.

`BenchmarkDot`: 768 numbers.

- [ ] **Step 2: Run both on the current code and note the time**

Run: `go test ./internal/semantic -run TestDotMatchesAPlainSum -bench BenchmarkDot`
Expected: PASS, about 1,000 ns/op on an M1 Max.

- [ ] **Step 3: Sum eight products at a time**

Use eight accumulators, then the plain loop for the rest. Reslice `a` and `b` by 8 each turn so the compiler can drop bounds checks.

- [ ] **Step 4: Check the speed and every user of `dot`**

Run: `go test ./internal/semantic ./internal/server -bench BenchmarkDot`
Expected: PASS, and at least 3 times faster than Step 2.

- [ ] **Step 5: Commit** `perf(semantic): sum eight products at a time in dot`

### Task 2: Whole-note vectors and the copy threshold

**Files:**
- Create: `internal/semantic/pairs.go`, `internal/semantic/pairs_test.go`, `internal/semantic/pairs_eval_test.go`

**Interfaces:**
- Produces:

```go
// noteSpan is one note's run of entries, entries[start:end].
type noteSpan struct {
	path       string
	start, end int
	whole      []float32 // sum of the note's full section vectors, unit length
}

func noteSpans(entries []entry) []noteSpan

const copyCloseness = 0.92
```

- Test helpers for Tasks 3 and 4:

```go
func at(deg float64) []float32 // {cos, sin}
func section(path, heading string, vec []float32) entry // Text is heading + " text"
func pairIndex(t *testing.T, entries ...entry) *Index // NewIndex over an empty vault, with entries and a complete Status set
```

- [ ] **Step 1: Write the failing test**

`TestNoteSpansGroupSectionsByNote`: entries `Long.md` at 0 and 90 degrees, then `Short.md` at 0 degrees. Expect two spans, `{Long.md 0 2}` and `{Short.md 2 3}`. `dot(spans[0].whole, at(45))` and `dot(spans[1].whole, at(0))` are both above 0.999. The entry vectors are unchanged after the call.

- [ ] **Step 2: Run it** (`go test ./internal/semantic -run TestNoteSpans`). Expected: does not compile, `noteSpans` undefined.

- [ ] **Step 3: Implement `noteSpans`.** Entries of one note are already next to each other. A sum that cannot be normalized stays as it is, so it is close to nothing.

- [ ] **Step 4: Run it again.** Expected: PASS.

- [ ] **Step 5: Add the real-vault report**

`TestPairEval` skips unless `CRYSTAL_COVE_EVAL` is set, and loads the index as `TestEval` does; move that shared setup into a helper in `eval_test.go`. For each 0.01 step from 0.86 to 0.99, log the number of note pairs in that step and up to 5 of them, spread evenly across the step.

- [ ] **Step 6: OWNER CHECKPOINT: set the threshold**

This needs from the owner: a vault folder, and a copy of its saved index from `~/.crystal-cove/semantic/`, or time to embed it. Point the eval file's `embedder` at a local `llama-server` that runs the same model.

Run: `CRYSTAL_COVE_EVAL=<file> go test ./internal/semantic -run TestPairEval -v -timeout 2h`

Show the owner the pairs. Set `copyCloseness` to the lowest step where that step and every step above it hold mostly real copies. If the owner cannot supply a vault, stop and ask. Do not ship 0.92 as if it were measured. Record in the constant's comment, in general words, what was measured on each side.

- [ ] **Step 7: Commit** `feat(semantic): compare whole notes and measure the copy threshold`

### Task 3: The pair scan

**Files:**
- Modify: `internal/semantic/pairs.go`, `internal/semantic/pairs_test.go`

**Interfaces:**
- Consumes: `noteSpans`, `copyCloseness`, `dot`, `groupVector(v []float32) []float32`.
- Produces:

```go
type PairKind string

const (
	PairLinks  PairKind = "links"
	PairCopies PairKind = "copies"
)

// NotePair names two notes, A before B in path order.
type NotePair struct{ A, B string }

func NewNotePair(a, b string) NotePair

type PairSide struct {
	Path        string
	HeadingPath []string
	Text        string
}

type Pair struct {
	A, B   PairSide
	Linked bool
}

type PairQuery struct {
	Kind PairKind
	// Scope names what Include selects, so equal scopes share a cached list.
	Scope   string
	Include func(a, b string) bool
	Linked  map[NotePair]bool
}

func scanPairs(ctx context.Context, entries []entry, q PairQuery) ([]Pair, error)

const (
	maxPairs     = 200
	rescorePairs = 1000
)
```

- [ ] **Step 1: Write the failing tests**

Each query includes every pair and has no links unless stated. `names(pairs)` gives `"A.md|B.md"` strings.

- `TestLinksRankByClosestSections`: `Long.md` has "Intro" at 0 and "Soil" at 90 degrees, `Near.md` has "Beds" at 95, `Far.md` has "Money" at 150. Links are `Long.md|Near.md`, `Far.md|Near.md`, `Far.md|Long.md`, in that order. The first pair's headings are `Soil` and `Beds`, and its texts are those sections' texts.
- `TestCopiesAndLinksDoNotOverlap`: `A.md` 0, `B.md` 3, `C.md` 10, `D.md` 90 degrees, with `A.md|B.md` linked. Copies are `A.md|B.md`, `B.md|C.md`, `A.md|C.md`; only the first has `Linked`. Links are `C.md|D.md`, `B.md|D.md`, `A.md|D.md`, none `Linked`.
- `TestPairFiltersRunBeforeTheCap`: 50 notes at 0 degrees, all linked to each other, plus `X.md` at 40 and `Y.md` at 75. Links has 101 pairs, and one is `X.md|Y.md`.
- `TestPairScopeIsAppliedToBothNotes`: the four notes of the second test, with an `Include` that rejects any pair holding `A.md`. No returned pair of either kind holds `A.md`.
- `TestPairListIsCappedInPathOrder`: 30 notes `N00.md` to `N29.md` at 0 degrees. Copies has 200 pairs. The first is `N00.md|N01.md`, and two runs are equal.
- `TestPairsAreRankedOnFullVectors`: vectors of 512 numbers, with `at(head)/√2` in places 0 and 1, and `at(tail)/√2` in places 256 and 257. `P1.md` is (0, 0), `P2.md` (0, 60), `Q1.md` (90, 180), `Q2.md` (130, 180). The first link pair is `Q1.md|Q2.md`, although `P1.md|P2.md` is closer on the first 256 numbers.
- `TestPairScanStopsWhenCancelled`: a cancelled context gives `context.Canceled`.

- [ ] **Step 2: Run them** (`go test ./internal/semantic -run 'Pair|Links|Copies'`). Expected: does not compile.

- [ ] **Step 3: Implement `scanPairs`**

For each note pair, with `ctx.Err()` checked once per outer note:

1. Skip it if `Include` rejects it, or if `Kind` is `links` and the notes are linked.
2. `copies`: the score is `dot(a.whole, b.whole)`; skip below `copyCloseness`. `links`: the score is the best `dot` over the two notes' `groupVector` sections. If it can enter the heap, compute the whole-note closeness and skip at or above `copyCloseness`. Checking last gives the same list and saves most whole-note comparisons.
3. Push to a min-heap (`container/heap`): 200 places for `copies`, 1,000 for `links`. Order by score, then path pair, so equal scores do not depend on scan order.

Then score `links` again with full vectors on the section pair already found. Find the section pair for `copies` now, with full vectors. Sort by score and then path pair, and cut to `maxPairs`. Return a non-nil slice. Compute `groupVector` once per section, before the loop, and only for `links`.

- [ ] **Step 4: Run them again.** Expected: PASS. If Task 2 set a threshold above 0.984, move the angles 3 and 10 closer together.

- [ ] **Step 5: Commit** `feat(semantic): scan a vault for its closest note pairs`

### Task 4: Cached lists, one scan at a time

**Files:**
- Create: `internal/semantic/pairs_cache.go`, `internal/semantic/pairs_cache_test.go`
- Modify: `internal/semantic/index.go` (`Index` gets `pairs pairCache`; `NewIndex` makes its gate)

**Interfaces:**
- Consumes: `scanPairs`, `PairQuery`, `buildID(scope string, sections []entry) string`, `mapTTL`, `ix.now`.
- Produces:

```go
type pairCache struct {
	gate  chan struct{} // holds one token while a call scans or reads lists
	lists map[string]*pairList
}

type pairList struct {
	pairs []Pair
	used  time.Time
}

const maxPairLists = 16

// SimilarPairs returns a shared list that callers must not change.
func (ix *Index) SimilarPairs(ctx context.Context, q PairQuery) ([]Pair, Status, error)
```

- [ ] **Step 1: Write the failing tests**

"Same list" means `&first[0] == &second[0]`. Use the four notes of `TestCopiesAndLinksDoNotOverlap`.

- `TestPairListIsReused`: a second equal query gives the same list. Another `Kind`, another `Scope`, and an added link each give a different one. With `B.md|D.md` newly linked, `links` no longer holds it.
- `TestPairListFollowsTheIndex`: after `ix.entries` is replaced without `D.md`, `links` is empty.
- `TestPairListExpiresAfterLastUse`: with `ix.now` injected, a use at 29 minutes keeps the list alive at 58 minutes. A gap of 30 minutes gives a new list.
- `TestPairListsAreBounded`: 17 scopes, with the clock moved 1 second before each. `len(ix.pairs.lists)` is 16, and the first scope gives a new list.
- `TestCallersShareOneScan`: 8 goroutines with equal queries all get the same list. Run with `-race`.
- `TestWaitingCallerCanGiveUp`: put a token in `ix.pairs.gate`, then call with a context that times out after 20 ms: `context.DeadlineExceeded`. A context cancelled before the call gives `context.Canceled`. Take the token out: the next call succeeds.

- [ ] **Step 2: Run them.** Expected: does not compile, `SimilarPairs` undefined.

- [ ] **Step 3: Implement `SimilarPairs`**

Return `ctx.Err()` first if it is set. Select on the gate and `ctx.Done()`. Take the snapshot after the gate, so a caller that waited sees the newest index. The key is `buildID` over all entries, with a scope string made of `"pairs"`, `Kind`, `Scope` and the sorted linked pairs, joined with `\x00`. Drop expired lists, return a hit and renew `used`, or scan, store and drop the least recently used list above 16. Do not store a failed scan.

- [ ] **Step 4: Run** `go test -race ./internal/semantic`. Expected: PASS.

- [ ] **Step 5: Commit** `feat(semantic): cache pair lists and share one scan`

### Task 5: The MCP tool

**Files:**
- Create: `internal/server/pairs.go`, `internal/server/pairs_test.go`
- Modify: `internal/server/semantic.go` (`addSemanticTools`, hint), `internal/server/arguments.go` (`toolChoices`), `internal/server/server.go:225` (`orphans` description), `internal/server/semantic_test.go`, `internal/server/enum_test.go`

**Interfaces:**
- Consumes: `Index.SimilarPairs`, `semantic.PairQuery`, `semantic.NewNotePair`, `scopeKey`, `resolverFor`, `eachNote`, `pageOf`, `excerpt`, `stillBuilding`.
- Produces:

```go
type similarPairsInput struct {
	Vault string `json:"vault,omitempty"`
	Kind  string `json:"kind"`
	folderFilter
	Offset int `json:"offset,omitempty"`
	Limit  int `json:"limit,omitempty"`
}

type SimilarPair struct {
	A            string   `json:"a"`
	B            string   `json:"b"`
	AHeadingPath []string `json:"a_heading_path,omitempty"`
	BHeadingPath []string `json:"b_heading_path,omitempty"`
	AExcerpt     string   `json:"a_excerpt"`
	BExcerpt     string   `json:"b_excerpt"`
	Linked       bool     `json:"linked"`
}

type SimilarPairsResult struct {
	Pairs      []SimilarPair   `json:"pairs"`
	Total      int             `json:"total"`
	NextOffset int             `json:"next_offset"`
	Index      semantic.Status `json:"index"`
}

func (s *Server) similarPairs(ctx context.Context, _ *mcp.CallToolRequest, in similarPairsInput) (*mcp.CallToolResult, *SimilarPairsResult, error)
func (f folderFilter) includesPair(a, b string) bool
func linkedPairs(v *vault.Vault) (map[semantic.NotePair]bool, error)
```

Give every input field, and each output field whose meaning is not plain, a `jsonschema` description in the style of `related_notes`. The one on `folders` is shared and says "only notes inside these folders", so the tool description must state the pair rule.

- [ ] **Step 1: Write the failing tests**

`newPairServer(t)` returns the server, vault and index, built like `newSemanticServer`, with these notes. Their closeness with `wordsEmbedder` was checked: Trip and Trip draft 0.96, every other pair below 0.5.

```go
const trip = "ferry tickets harbor hotel museum passport luggage train station map breakfast sunset beach market bridge castle"

// Plans/Trip.md:         trip
// Archive/Trip draft.md: trip + " [[Trip]]"
// Plans/Packing.md:      "passport luggage tickets map socks charger raincoat toothbrush"
// Budget.md:             "savings income expenses rent [[Packing]]"
```

If Task 2 set a threshold above 0.95, add words to `trip` until the copy pair passes it.

- `TestSimilarPairsCopies`: one pair, `Archive/Trip draft.md` and `Plans/Trip.md`, `linked` true, both excerpts hold "ferry".
- `TestSimilarPairsLinks`: over `testSession`, 4 pairs. The first is `Plans/Packing.md|Plans/Trip.md`. The copy pair and `Budget.md|Plans/Packing.md` are absent. The raw JSON has no `"score"`.
- `TestSimilarPairsSeesANewLink`: write `Plans/Packing.md` again with ` [[Trip]]` added and do not refresh. The Packing and Trip pair is gone from `links`.
- `TestSimilarPairsFolders`: `folders: ["Archive"]` gives only pairs with the draft, and their other notes are outside Archive. `exclude_folders: ["Archive"]` gives no pair with the draft. With both `folders: ["Plans"]` and `exclude_folders: ["Archive"]`, every pair has a Plans note and no Archive note. `Plans` and `Plans/` give equal results.
- `TestSimilarPairsPages`: `limit` 3 gives 3 pairs, `total` 4 and `next_offset` 3. Offset 3 gives the last pair and -1. Offset 99 is an error.
- `TestSimilarPairsLeavesOutDeletedNotes`: remove `Archive/Trip draft.md` from disk without a refresh. `copies` has `total` 0.
- `TestSimilarPairsWithNothingToPair`: a refreshed vault with one note gives `"pairs":[]` in the raw JSON and no error.
- `TestSimilarPairsWithBrokenFrontmatter`: add a note that starts `---\ntags: [\n---\n`, refresh, and call both kinds without error.
- `TestSimilarPairsWhileBuilding`: like `TestSearchNotesWhileBuilding`, the error holds "still being built".
- `TestSimilarPairsRejectsABadKind`: with `toolError`, `kind: "both"` and a missing `kind` each give an error that holds "kind".
- `TestSimilarPairsAdvertisesItsKinds`: list the tools of `newPairServer` and find the enum `links`, `copies` on `kind`. Move the schema check in `enum_test.go` into a helper and use it for both servers.
- Extend `TestSemanticToolsOnlyWhenEnabled`: `similar_pairs` is absent with semantic search off, and present on a read-only server. The `orphans` description names `similar_pairs` only when it is registered.

- [ ] **Step 2: Run them** (`go test ./internal/server -run 'SimilarPairs|SemanticTools|Choice'`). Expected: does not compile.

- [ ] **Step 3: Implement the handler**

- `includesPair`: neither note in `ExcludeFolders`, and at least one in `Folders` when that is set.
- `linkedPairs`: one pass with `eachNote`, skipping links to the note itself.
- Pass `scopeKey(in.folderFilter)` as `Scope`.
- After `SimilarPairs`, drop pairs with a note that `v.Notes()` no longer lists. This runs after the cap on purpose: only notes deleted since the last refresh are affected.
- No pairs and an index that is not complete: return `stillBuilding`.
- Do not check `kind` in the handler. The enum rejects other values before it runs.

- [ ] **Step 4: Register the tool**

Add `"similar_pairs": {"kind": {"links", "copies"}}` to `toolChoices`, built from the `semantic` constants. Append to the `orphans` description through `semanticHint`: ` For pairs of notes that should link to each other, use similar_pairs.` Tool description:

> Scan a whole vault for pairs of notes that are close in meaning. kind links lists notes that no link connects in either direction, closest first, as ideas for new links. kind copies lists notes that say nearly the same thing, as candidates to merge; linked marks copies that already link to each other. Each pair shows the section of each note that matched, as a heading path for get_section and an excerpt. The list always holds the nearest pairs, so judge each by its excerpts, and read both notes before you merge or delete one. With folders, at least one note of the pair is inside them; with exclude_folders, neither is. Each kind stops at 200 pairs. The first call after a change scans the vault and can take several seconds or more. Results come in pages: pass next_offset as offset. For notes close to one note, use related_notes.

- [ ] **Step 5: Run** `go test -race ./internal/server`. Expected: PASS.

- [ ] **Step 6: Commit** `feat(similar_pairs): list note pairs to link or merge`

### Task 6: Docs and the real-vault check

**Files:**
- Modify: `docs/search.md`, `docs/tools.md`, `docs/configuration.md:27`, `.env.example:73`, `site/index.html:410`, `README.md:213`, `CLAUDE.md` (semantic bullet and the `internal/semantic` entry), `internal/semantic/pairs_eval_test.go`

- [ ] **Step 1: Update the docs**

- `docs/search.md`: a table row, "Which notes should be linked or merged?", and a `## similar_pairs` section after `related_notes`. It covers the two kinds, ranking by closest section, whole-note comparison for copies, the measured threshold, no score, the 200 cap, the folder rule, and when a new scan is needed.
- `docs/tools.md`: a table row after `related_notes`, one sentence in the semantic section, and the scan time and memory in the Cost item.
- The other files: add `similar_pairs` where they list the semantic tools. `CLAUDE.md` also records that filters run inside the scan and why links are read on every call.
- Leave `CHANGELOG.md` and `Version` alone.

- [ ] **Step 2: Check the generated contents**

Run: `node scripts/generate-toc.js && node --test scripts/generate-toc.test.js`. Expected: PASS.

- [ ] **Step 3: OWNER CHECKPOINT: check quality and time**

Extend `TestPairEval` to log the top 20 of each kind, with links read from the vault through `internal/notes`, plus the section count and the time of one uncached `SimilarPairs` call. Run it as in Task 2. The owner marks which pairs are useful. If one note, one group of similar notes, one shared file name or short sections fill the top of `links`, stop and propose the limit of 3 pairs per note with these results.

- [ ] **Step 4: Run every gate**

Run: `gofmt -l . && go vet ./... && go test ./... -coverprofile=coverage.out -covermode=atomic && go tool cover -func=coverage.out | tail -1`
Expected: no format or vet output, all PASS, total 95.0% or more.

Run: `gosec ./...`. Expected: no new finding.

- [ ] **Step 5: Commit** `docs: describe similar_pairs`

- [ ] **Step 6: Open a draft PR**

Remove `docs/superpowers` in its own commit, as the repo did before (`d60fb5b`). Push the branch and open a draft PR that closes #117. Put in it only counts: useful pairs out of 20 for each kind, scan time, section count and machine.
