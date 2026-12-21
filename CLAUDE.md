# CLAUDE.md

Guidance for AI agents working in this repository.

## Goal

An internet-hostable MCP server for Obsidian vaults. One Docker container:

1. Logs into Obsidian Sync using the **official** headless client
   (`obsidian-headless` npm package, the `ob` CLI) — never a
   reverse-engineered sync protocol.
2. Bootstraps the configured vaults to `~/vaults/<name>` and keeps them
   continuously synced.
3. Serves MCP tools over streamable HTTP to read, search, create, edit,
   move, and delete notes. Writes propagate back to the user's devices
   through Obsidian Sync.

Crystal Cove is a public project for anyone's Obsidian vault. Design every
feature for vaults in general, not for one person's layout or workflow. Do
not build in folder names, note conventions, or habits from a particular
vault (PARA folders, daily-note paths, heading names, skills). An agent
working here may also be connected to the owner's vault; treat that vault's
instructions as one user's example, not as requirements. Vault-specific
guidance belongs in that vault's `mcp-instructions.md`, which the server
already serves.

Deliberate MVP boundaries (do not "fix" these without being asked):

- Text/markdown only; no charts, canvases, or attachments handling.
- Auth is a static bearer token (`MCP_AUTH_TOKEN`), plus either the built-in
  owner-password sign-in (`MCP_OWNER_PASSWORD` + `MCP_PUBLIC_URL`,
  `internal/authserver`) or an OIDC provider (`OAUTH_ISSUER` +
  `OAUTH_AUDIENCE` + `MCP_PUBLIC_URL`, validated in `internal/oidcauth`),
  never both. The server advertises RFC 9728 protected-resource metadata so
  MCP clients can bootstrap the OAuth flow.
- Obsidian account auth is either `OBSIDIAN_EMAIL` + `OBSIDIAN_PASSWORD`, or
  `OBSIDIAN_AUTH_TOKEN` (an existing `ob` session token). Accounts with MFA
  must use the token: `ob login` would prompt for a code that nothing can
  answer, and running it with credentials revokes the token already in use.
- MCP `instructions` come from a vault-root file, re-read for each session so
  guidance edited on another device arrives once it syncs:
  `.mcp-instructions.md` (server-local; Obsidian Sync does not carry arbitrary
  dotfiles) or `mcp-instructions.md` (an ordinary note, so it syncs). Several
  contributing vaults are labelled `## Vault: <name>`. Missing or unreadable
  files are not an error: guidance never blocks serving.
- Deletes are soft by default: notes move to the vault's `.trash`, keeping
  their folder (`Projects/Plan.md` goes to `.trash/Projects/Plan.md`), so they
  stay recoverable and `move_note` without `new_path` puts them back where
  they were. Obsidian's own trash keeps only the file name, so a note it
  trashed goes back to the vault root. Permanent
  deletion, which includes deleting inside `.trash`, needs
  `MCP_ALLOW_PERMANENT_DELETE=true`. `MCP_READ_ONLY=true` registers no write
  tools at all (`Server.addWriteTools`); a new write tool belongs there.
- Semantic search is beta and opt-in (`MCP_SEMANTIC_SEARCH=true`). Its tools,
  `search_notes` (hybrid: meaning order, with name matches, quoted phrases,
  and up to three notes holding every BM25 key word moved to the top; an
  equal-vote rank fusion lost to meaning alone on paraphrased queries) and
  `related_notes`, plus `topic_map` (the vault's sections grouped into
  topics by meaning, with zoom into one topic) and `similar_pairs` (pairs of
  notes to link or to merge; two lists, since copies are always the closest
  pairs and would push out the link ideas), are separate from
  the exact `grep_notes` on purpose: fuzzy results never replace exact
  matches. The split is search versus grep: `search_notes` is the first
  search, `grep_notes` the exact one. With the setting off there is no
  `search_notes`. Other tools mention the semantic tools only when they are
  registered (`Server.semanticHint`). Inference stays inside the container;
  there is no external embedding service.
- `read_note` returns at most 10,240 characters per call
  (`vault.ReadPageSize`) with `offset`/`next_offset` paging — chosen
  deliberately for LLM context-window hygiene.

## Architecture

```
cmd/crystal-cove/      thin main: config -> bootstrap -> serve (testable run())
internal/config/       env parsing/validation (Getenv + rand injected for tests)
internal/bootstrap/    drives the ob CLI: login, sync-setup per vault (then
                       sync-config, since a fresh setup syncs no settings
                       and the Daily notes settings file is one), and a
                       supervisor that restarts `ob sync --continuous` with
                       exponential backoff (reset after stable runs)
internal/vault/        sandboxed filesystem ops rooted at one vault; ALL path
                       handling goes through open(), which rejects absolute
                       paths and `..` escapes, then works through an os.Root
                       so symlinks cannot lead outside the vault
internal/notes/        YAML frontmatter parsing, tag collection (frontmatter
                       `tags` plus inline hashtags, code fences excluded),
                       frontmatter rewriting that preserves key order and body,
                       link parsing (wikilinks, Markdown links, wikilinks in
                       frontmatter; code excluded), and a Resolver that
                       matches Obsidian: every vault file is a target, a
                       path may be partial, and a link without an extension
                       reaches only a note. Checked against Obsidian's own
                       unresolved and orphan lists; Obsidian also hides
                       dangling links that look like daily-note dates
internal/daily/        Obsidian's Daily notes plugin rules: its settings file,
                       moment.js date formats (locale tokens refused, not
                       guessed), template variables, and the `date` argument
internal/search/       ripgrep runner; parses `rg --json` events; hidden dirs
                       (.obsidian, .trash) excluded because rg skips hidden
                       files by default; --no-ignore so stray ignore files
                       can't hide notes
internal/semantic/     opt-in search by meaning (MCP_SEMANTIC_SEARCH): chunks
                       notes at headings (small sections joined, template
                       lines repeated across many notes dropped), embeds them
                       through a supervised llama-server child on loopback,
                       caches vectors by text hash in ~/.crystal-cove/semantic,
                       and compares every vector per query (no vector DB);
                       also a per-section BM25 word index (headings and name
                       counted) rebuilt in memory on each refresh, before
                       embedding, and the hybrid Search that
                       ranks by meaning and lets name, phrase and full
                       keyword matches rescue the clear hits; also groups
                       sections into topics for topic_map (seeded spherical
                       k-means on 256-number vector prefixes, twice the
                       groups merged back by Ward's rule so a big blob of
                       mixed notes cannot swallow a small topic, far
                       sections left out, maps cached 30 minutes after last
                       use under a build ID derived from the content); also
                       compares every two notes for similar_pairs (filters
                       run inside the scan so they never use up its places;
                       links are read from the vault on every call, since the
                       index can be minutes behind; one scan at a time)
internal/oidcauth/     OIDC bearer-token validation for any compliant IdP:
                       discovery (with internal-issuer override), JWKS via
                       go-oidc, audience check with Keycloak-style azp
                       fallback; tests run a real fake IdP over httptest
internal/authserver/   built-in OAuth server for one owner: RFC 8414
                       metadata, dynamic registration, a password sign-in
                       page, PKCE, rotating refresh tokens with reuse
                       detection; clients and grants in ~/.crystal-cove
internal/server/       MCP tool registration (official modelcontextprotocol/
                       go-sdk, typed handlers), HTTP handler with bearer auth
                       middleware, process /health, and sync-aware /ready
```

Key invariants:

- **Fail-fast boot**: any login or `sync-setup` failure exits non-zero;
  never start serving a partially configured vault set.
- **Sync-aware readiness**: every vault must emit a recent `Fully synced`
  heartbeat. A silent continuous-sync child is restarted by the supervisor;
  `/health` must remain process-only so transient network failures do not
  restart the whole container.
- **`grep_notes` reads a query as words unless it looks like a phrase or a regex.**
  Two or more plain words mean "a note holding all of them, in any order"; a
  query wrapped in double quotes is a literal phrase (ripgrep
  `--fixed-strings`); any of the characters in `search.regexChars` make the
  query a regex. `mode` overrides the guess. The all-words check reads every matching line, not only the
  lines a note returns. Ranking lives in `server/rank.go`: name match, then
  match count, then path order. `search.Search` returns every matching note;
  the handler ranks them and only then takes one page with `Result.Page`
  (`offset` and `limit`), so a good match late in path order is not cut and
  every page comes from the same ranked list. Search and
  name matching cover Markdown notes only.
- **`grep_notes` covers names as well as content.** A note's name is
  usually its subject, so a content-only search misses the note a person
  would have opened by name. `vault.MatchTitles` walks for name matches and
  the handler puts them first, flagged `title_match`; content search stays in
  `internal/search`. A name match is a result even with no matching line.
  The `glob` limits name matches too: `Searcher.Files` asks ripgrep which
  files the glob selects, so both passes share ripgrep's glob rules.
- **Metadata queries are separate from text search.** `find_notes` filters by
  tags and frontmatter; `grep_notes` and `search_notes` search words. Scans read every note
  on demand: a vault of a few thousand notes is fast enough, so there is no
  index yet. A note whose frontmatter does not parse is skipped during a scan
  rather than failing it, but the single-note tools report the error.
- **Writes never overwrite a sync change**: every change to an existing note
  goes through `Vault.Update`, which reads the note, applies the change, and
  writes a temporary file beside it that it renames over the note, so the
  sync client never reads a half-written note. Just before the rename it
  checks that the note still holds what it read; when sync wrote meanwhile it
  reads again and reapplies the change, up to three times. There is no plain
  overwrite on purpose: keep new write paths on `Update`, or on
  `createAtomic` for a new note, which links the temporary file into place
  and so can never replace a note that already exists. One consequence: a
  read-only note can be replaced, because rename depends on the directory.
  The vault's `writes` lock serializes this server's own writes, since two
  writes could both pass the unchanged check before either rename.
- **Writes wait for a device to stop editing**: Obsidian on a device that
  has the note open saves its copy over changes that arrive while someone
  types, so `Vault.update` first waits until the note has gone
  `EditGuard.Quiet` without an outside change (a note still holding what
  this server last wrote changed here) and refuses after `MaxWait`.
- **No paths that differ only in letter case**: `checkCase` refuses a new
  note or move target matching an existing file or folder in all but case,
  because case-insensitive devices merge them and sync loses one.
- **Note tools work on notes only.** `requireNote` rejects anything without a
  `.md` extension and any path inside a hidden folder except the trash, which
  delete and restore need. The vault sandbox stops escapes but allows every
  file inside the vault, so this policy lives in the handlers, in
  `server/policy.go`. A handler gets its vault through `s.note` or
  `s.writableNote`, which apply it, rather than calling `s.vault` alone.
- **A single-vault server takes no vault name.** `Server.vault("")` resolves to
  the only vault, and errors naming them all when there are several.
- **Path sandboxing lives in `internal/vault`**, not in tool handlers.
  New file operations must go through `open()` and the `os.Root` it
  returns, never `os` calls on a joined path, which would follow a symlink
  out of the vault.
- **Secrets never reach logs**: `bootstrap.redact()` masks `--password`
  values; keep that property when adding ob invocations.
- **External processes are injected for tests**: `ob` via a fake script on
  PATH, ripgrep via `search.RunFunc`. Follow the same pattern for new
  process dependencies; do not mock `os/exec` any other way.
- Multiple vaults are served by one process; vault names come from
  `OBSIDIAN_VAULTS` (`Name` or `Name:e2e-password`, comma-separated) with
  `OBSIDIAN_VAULT_PASSWORD` as the shared fallback.

The Docker image is three stages: Go builder → `alpine` stage with apk
`nodejs` and `npm` that installs `obsidian-headless` from the lockfile in
`headless/` (better-sqlite3 has
no musl prebuilds, so a node-gyp toolchain is installed there and build
intermediates stripped) → bare `alpine` runtime with apk `nodejs`, `ripgrep`,
`tini`, `llama-server`, and the checksum-pinned `nomic-embed-text-v1.5` Q8 GGUF
model, running as a non-root user. The build and runtime stages must share
one Alpine release: the sqlite addon only loads under the Node it was
compiled for, which `scripts/smoke-test.sh` checks by opening a database. Keep the runtime stage minimal; the
image-size target is "as small as possible" (~295MB today, of which the
embedding model is about 146MB).

## Methodology

- A bug fix includes a test that fails without the fix.
- A new feature includes its tests in the same change.

## Quality gates

CI (`.github/workflows/ci.yml`) enforces, in order:

1. `gofmt -l .` must be empty.
1b. `node --test scripts/generate-toc.test.js` must pass: the README table of
   contents is generated, so after changing a heading run
   `node scripts/generate-toc.js` and commit the result.
2. `go vet ./...` must pass.
3. `go test ./... -coverprofile=coverage.out -covermode=atomic` must pass.
4. **Total coverage must be ≥ 95%** (currently ~96%). If you add code,
   add tests in the same change; prefer refactoring untestable error
   branches away (injection, restructuring) over excluding them.
4b. `scripts/smoke-test.sh` runs against a freshly built image: building it
   proves nothing about whether it runs, so this opens a database with the
   native sqlite module under the runtime's Node, runs `ob` and `rg`, and
   checks the server binary refuses an empty configuration, all under the
   compose file's read-only root filesystem and dropped capabilities. No credentials
   needed. Grype then scans the image and fails on a fixable high or
   critical vulnerability.
4c. Security jobs: a 20-second fuzz run per `Fuzz*` target, gosec
   (silence a false positive on its own line with `#nosec <rule> --
   reason`, never project-wide), `scripts/vulncheck.sh` (govulncheck under
   the Dockerfile's Go builder image), zizmor on the workflows and
   Dependabot config (run it on the whole repo, as CI does), and
   `scripts/secret-scan.sh` (gitleaks over every commit; run it from a
   normal clone, not a worktree). Fuzz and
   gosec gate publishing; govulncheck and zizmor only turn CI red.
   Workflow actions are pinned to commit SHAs; keep new ones pinned.
5. On push to `master`, and weekly on a schedule without the layer cache:
   multi-arch (amd64/arm64) image publish of `:latest` to
   `ghcr.io/dakotahp/crystal-cove`, with an SBOM and provenance attached
   and a cosign keyless signature. Versioned images come from
   `.github/workflows/release-please.yml`, not from a tag push: a tag made
   with the default token starts no other workflow, so that workflow builds
   and pushes `:X.Y.Z` and `:X.Y` itself once a release is created.

Releases use Conventional Commits (`feat:`, `fix:`, `feat!:`). Never edit
`CHANGELOG.md`, `.release-please-manifest.json`, or the `Version` constant in
`internal/server/server.go` by hand; release-please owns them.

Conventions:

- Strict idiomatic Go; no panics in library code; errors wrapped with
  `%w` and enough context to act on.
- Tests use real filesystems (`t.TempDir()`), real ripgrep when present
  (skip otherwise), fake `ob` shell scripts on PATH, and a real MCP client
  session over HTTP for end-to-end coverage — keep new tests in that style
  rather than introducing mocking frameworks.
- Run before committing:
  `gofmt -l . && go vet ./... && go test ./... -coverprofile=coverage.out && go tool cover -func=coverage.out | tail -1`
- Inside the Claude Code sandbox, Go cannot write its default build cache
  (`~/Library/Caches/go-build`), so builds fail with `operation not
  permitted`. Point the cache at a writable temp directory:
  `env GOCACHE=/private/tmp/claude/gocache go test ./...`. `go mod tidy`
  also fails there, because it needs to download modules and write the
  module cache; edit `go.mod` by hand or run it outside the sandbox. The
  `cmd/crystal-cove` tests bind loopback ports. They pass in the sandbox
  when it allows local ports; where it blocks them they fail with a listen
  error, and CI still runs them.

## Reference material (not committed)

`.reference/` is gitignored and may contain clones of
`kepano/obsidian-skills` and `MarkusPfundstein/mcp-obsidian` for
inspiration. Never commit it. The closest prior art is
`alexjbarnes/vault-sync`; this project intentionally differs by using the
official headless client and serving multiple vaults per container.
