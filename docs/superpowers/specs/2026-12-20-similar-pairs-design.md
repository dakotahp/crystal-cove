# similar_pairs design

Issue: #117. Status: approved by the owner on 2026-12-20.
Items marked **(call)** are the author's proposals, not decisions the owner made.

## Intent

Notes on the same subject often have no link, and some notes say the same
thing twice. An agent cannot find these across a vault today without one
`related_notes` call per note. `similar_pairs` finds them in one call.

## Goals

- List pairs of notes to connect, and pairs of notes to merge.
- Show the two sections that matched, so an agent can judge without reading
  both notes.
- Stay usable on a small CPU.

## Non-goals

- It changes no notes.
- No new model, no larger image, no rule built for one vault's layout.
- `related_notes` keeps its behavior.

## Approaches

1. **One mixed list.** Simplest, but the closest pairs come first, so copies
   push connection ideas off the end of a capped list.
2. **One tool, two lists. Chosen by the owner.** The caller asks for `links`
   or `copies`. Each has its own order and cap. Seeing both takes two calls.
3. **One list with a limit per note.** More variety, but it hides members of a
   large group of copies.

## Input

- `kind`, required: `links` or `copies`, advertised as an enum through
  `toolChoices`, so the SDK rejects any other value before the handler runs.
- `vault`, `folders`, `exclude_folders`, `offset`, `limit` (default 10), as in
  the other semantic tools.
- There is no `unlinked` input: `links` always means "not linked yet".
- Folder scope **(call)**: with `folders`, at least one note of the pair must
  be inside, so a project folder can find links into the rest of the vault.
  With `exclude_folders`, neither note may be inside. This needs a new pair
  check, because `folderFilter.includes` takes one path.

## Output

Per pair:

- `a`, `b`: paths, in path order.
- `a_heading_path`, `b_heading_path`, `a_excerpt`, `b_excerpt`: the closest
  section pair.
- `linked`: either note links to the other. Always false for `links`.

Also `total`, `next_offset` and `index` status. No score: closeness has no
fixed meaning across vaults. An index with no pairs that is still building
gives the `stillBuilding` error.

## The two lists

- **copies**: whole-note closeness is at or above a copy threshold, closest
  first. Linked copies are included. A shared file name alone does not make a
  copy **(call)**.
- **links**: neither note links to the other and the pair is not a copy.
  Ranked by the closest section pair.
- Ties go by path order. Each list holds at most 200 pairs. Every filter runs
  before that cap.
- One exception **(call)**: a note deleted since the last index refresh is left
  out after the cap, so an agent that just merged a copy does not see it again.
- **The copy threshold is not settled.** `nearCopy` (0.92) was measured in
  `startWith`, which adds up only a note's sections inside one topic, not the
  whole note. Start from 0.92, and set the final value from real pairs before
  the rest is built. Leave the `topic_map` value alone.

## Scan

- Entries of one note are next to each other in the index. Go through the notes
  two at a time. Skip a pair that the filters, the links or the copy rule leave
  out, before any section is compared.
- For each pair left, find its closest section pair on the 256-number prefixes
  `topic_map` uses. Keep the best 1,000 pairs in one heap, score them again with
  all 768 numbers, and keep 200 **(call)**.
- For `copies`, compare whole-note vectors in full, then find the closest
  section pair only for the pairs that are kept.
- There is no limit of candidates per note, so a filter cannot hide a pair.
  Memory is the prefixes (about 10 MB for 10,000 sections) and the heap.
- Unroll `dot` to add eight products at a time. On made-up vectors for 10,000
  sections, one M1 Max core took 3 s instead of 15 s with 256 numbers, and
  9 s instead of 54 s with 768. The `internal/semantic` tests pass with it. The
  `internal/server` tests are not run with it yet.
- Stop when the request is cancelled.

## Cache

- Read the vault's links on every call. The index can be minutes behind a new
  link.
- Cache each finished list for 30 minutes after last use, at most 16 lists.
  The key covers the indexed content, `kind`, the folder filter and the set of
  linked pairs. A new link gives a new key, so the list is never out of date.
- Cost of this: any edit, new link or new filter needs a new scan. A link is
  text in a note, so adding one changes the content and needs a scan anyway.
- Pages of an unchanged vault come from one cached list. After an edit, offsets
  can shift, as in the other paged tools.
- Use a lock separate from `topic_map`. Run one scan at a time per vault. Other
  callers wait, use the cached list if it fits, and stop waiting when their own
  request is cancelled.
- While the index is still building, return what is found with the `index`
  status. A partly indexed note can look like a copy until it is complete.

## Code

- `internal/semantic`: a new file for the scan and cache. The whole-note vector
  is new code. If it shares a helper with `startWith`, the helper takes a list
  of sections, so `topic_map` results do not change.
- `internal/server`: a new handler, registered in `addSemanticTools`, with
  `kind` in `toolChoices`. Build the set of linked pairs with `resolverFor` and
  `eachNote`.
- Docs: `docs/search.md` (table and section), `docs/tools.md` (table, prose and
  the cost note), `docs/configuration.md`, `.env.example`, `site/index.html`,
  `README.md` and `CLAUDE.md` (two places).

## Tests and checks

- First, on a real vault, before the rest is built: read pairs around 0.92 and
  set the copy threshold.
- Unit tests: ranking, one entry per pair, no same-note pairs, copies kept out
  of links, filters before the cap, cache reuse, expiry and limit, one scan for
  callers at the same time, cancellation.
- Server tests over a real MCP session: registration, both kinds, a bad kind,
  folder scope, a new link seen on the next call, paging, incomplete index.
  Extend `enum_test.go` and the semantic registration test.
- Total coverage stays at 95% or more.
- At the end, read the top 20 of each list on a real vault. Record how many are
  useful, the cold scan time and the section count in the PR.
- That check also shows whether `links` is crowded by short sections, by groups
  of similar notes, or by notes with the same file name (the name is part of
  every section's vector). If so, limit `links` to about 3 pairs per note.

## Left to the builder

Names of types and files, and the wording of the tool description.
