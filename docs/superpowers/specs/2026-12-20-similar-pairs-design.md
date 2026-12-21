# similar_pairs design

Issue: #117. Status: waiting for approval.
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

- `kind`, required: `links` or `copies`. Any other value is an error that
  names both.
- `vault`, `folders`, `exclude_folders`, `offset`, `limit` (default 10), as in
  the other semantic tools.
- There is no `unlinked` input: `links` always means "not linked yet".
- Folder scope **(call)**: with `folders`, at least one note of the pair must
  be inside, so a project folder can find links into the rest of the vault.
  With `exclude_folders`, neither note may be inside.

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

- **copies**: whole-note closeness is at least `nearCopy` (0.92), closest
  first. Linked copies are included. A shared file name alone does not make a
  copy **(call)**.
- **links**: neither note links to the other and the pair is not a copy.
  Ranked by the closest section pair.
- Ties go by path order. Each list holds at most 200 pairs. Every filter runs
  before that cap.

## Scan

- Compare sections on the 256-number prefixes `topic_map` uses.
- Keep the 50 closest other notes for each note **(call)**, then score those
  pairs again with all 768 numbers. Limit: a note with 50 closer notes that
  are all filtered out can miss a link idea.
- Compare whole-note vectors in full to find copies.
- Unroll `dot` to add eight products at a time. On made-up vectors for 10,000
  sections, one M1 Max core took 3 s instead of 15 s with 256 numbers, and
  9 s instead of 54 s with 768. The last digits of a score can change, so the
  existing search tests must still pass.
- Stop when the request is cancelled.

## Cache

- Cache the scan of the whole vault, before filters, keyed by indexed content
  and kept 30 minutes after last use. Both kinds, every folder filter and
  every page use the same scan.
- Read links from the vault on every call. Never cache them: the index can be
  minutes behind a new link.
- Use a lock separate from `topic_map`, so a scan does not block it.

## Code

- `internal/semantic`: a new file for the scan and cache. Move `nearCopy` and
  the whole-note vector code to one shared place.
- `internal/server`: a new handler, registered in `addSemanticTools`. Build
  the set of linked pairs with `resolverFor` and `eachNote`.
- Docs: `docs/search.md`, `docs/tools.md`, `site/index.html`, the README if it
  lists the semantic tools, and `CLAUDE.md`.

## Tests and checks

- Unit tests: ranking, one entry per pair, no same-note pairs, copies kept out
  of links, filters before the cap, cache reuse and expiry, cancellation.
- Server tests over a real MCP session: registration, both kinds, a bad kind,
  folder scope, a new link seen without a new scan, paging, incomplete index.
- Total coverage stays at 95% or more.
- On a real vault, read the top 20 of each list. Record how many are useful,
  the cold scan time and the section count in the PR.
- That check also shows whether short sections, or groups of similar notes
  below the copy threshold, crowd `links`. Add a rule only if they do.

## Left to the builder

Names of types and files, the shape of the per-note store, and the wording of
the tool description.
