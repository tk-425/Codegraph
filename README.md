# CodeGraph

**CodeGraph** is a powerful, local code indexing and intelligence tool designed to help developers and AI agents understand codebases. It leverages the **Language Server Protocol (LSP)** to generate precise call graphs, symbol tables, and type hierarchies, storing them in a local SQLite database for instant querying.

> **AI-Ready**: CodeGraph is built with AI agents in mind. It provides structured "Skills" that allow agents like Claude and Gemini to navigate your code autonomously.

---

## 🚀 Features

- **Multi-Language Support**: automatic language-server integration for Go (`gopls`),
  Python (`pyright`), TypeScript/JavaScript and TSX/JSX (native `tsc --lsp` or
  `typescript-language-server`), Java (`jdtls`), Rust (`rust-analyzer`), Swift
  (`sourcekit-lsp`) and OCaml (`ocamllsp`), with Tree-sitter symbol extraction as the
  fallback tier (and the only tier for C, C++ and C#). See
  [Language capabilities](#language-capabilities-and-verification) for what is verified.
- **Precise Call Graphs**: Uses actual compiler/LSP data, not just regex matching.
- **Local & Offline**: All data is stored in `.codegraph/` within your project. No cloud upload.
- **Incremental Indexing**: Only re-indexes files that have changed.
- **Global Registry**: internal registry tracks all your projects (`codegraph projects`).
- **Resilient**: Falls back to Tree-sitter syntax extraction when a language server is unavailable; fallback output is labelled as syntax-extracted, never as semantic.

## 📦 Installation

```bash
# Clone the repository
git clone https://github.com/tk-425/Codegraph.git
cd Codegraph

# Build the binary
go build -o codegraph ./cmd/codegraph

# Move to your PATH (optional)
mv codegraph /usr/local/bin/
```

### Upgrading from v0.9.0 (shipped in v0.10.0+)

Existing **format-2 indexes remain readable without a rebuild**. Symbol identities,
call endpoints and existing stored fields keep their meanings. No `build --force`
is required for this upgrade; see the [v0.10.0 notes](CHANGELOG.md#v0100-2026-11-11).

- Queries stay read-only. Before the first newer build, optional snapshot/attempt
  metadata is unavailable, historical relationship evidence is `unknown`, and
  freshness is `unchecked`. An unavailable publication time is not source mtime.
- An ordinary `codegraph build` adds optional reporting tables, evidence columns
  and persistent invalidation triggers. If trustworthy quality metadata is absent,
  that build re-extracts current inputs to establish provenance; later unchanged
  builds retain their publication ID and time.
- v0.9.0 can still read and build an extended format-2 index. Its graph, manifest
  and provider writes invalidate newer quality metadata instead of leaving stale
  claims visible. Even an older no-op build may invalidate metadata because it
  rewrites provider state. A subsequent ordinary newer build restores reporting.
  A failed publication rolls back invalidation along with graph changes. If another
  writer changes the stored graph during newer extraction, publication fails with
  an explicit retry message rather than attaching claims to a concurrent graph.
- This adds no stricter hierarchy uniqueness constraint that would reject an
  older writer's duplicate inserts. Missing historical evidence is never invented.

The previously considered format-3 bump was unnecessary: these are additive
reporting fields, not changed graph identities. Recoverable transitions remain
appropriate for genuinely incompatible formats (such as pre-format-2 indexes),
not a reason to require rebuilding compatible ones.

### Recommended Tools (LSP)

CodeGraph works best with Language Servers installed for precise call graphs and type hierarchies. If an LSP is not found, CodeGraph will **automatically fallback to Tree-sitter** for symbol extraction.

- **Go**: `go install golang.org/x/tools/gopls@latest`
- **Python**: `pip install pyright`
- **TypeScript**: install TypeScript in each project (`npm install -D typescript`). For older projects, also install `typescript-language-server` (`npm install -g typescript-language-server`). TypeScript 7+ projects use the local native LSP (`tsc --lsp --stdio`); older projects use `typescript-language-server --stdio`. Explicit `.codegraph/config.toml` commands override automatic selection.
- **Rust**: `rustup component add rust-analyzer`
- **Java**: `brew install jdtls` (macOS) or via [official setup](https://github.com/eclipse/eclipse.jdt.ls#installation)
- **Swift**: Included with Xcode (`sourcekit-lsp`)
- **OCaml**: `opam install ocaml-lsp-server`

### Language capabilities and verification

Symbol extraction runs through the configured language server when one starts and
falls back to Tree-sitter syntax extraction otherwise; the extraction provider is
recorded per file and surfaced in query output. Semantic call and hierarchy results
depend on the server advertising the capability; syntax-inferred calls are labelled
as such and never presented as semantic.

| Language | Default server | Verified in this repository's checks |
| :--- | :--- | :--- |
| Go | `gopls` | Real-server end-to-end: build, distinct method identities, search and stored call queries. Opt in with `go test -tags integration -count=1 ./cmd/codegraph` (requires `gopls` on PATH; skips explicitly without it). |
| Python | `pyright-langserver` | Automatic selection and transport behaviour with scripted protocol peers; no real-server run. |
| TypeScript / JavaScript / TSX / JSX | native `tsc --lsp` (TS 7+) or `typescript-language-server` | Selection and transport with scripted peers and resolver tests; TSX/JSX extraction limitations are documented; no real-server run. |
| Java | `jdtls` (per-project `-data` workspace) | Effective-argument and health-selection tests with isolated executable fixtures; no real-server run. |
| Rust | `rust-analyzer` | Selection only; no real-server run. |
| Swift | `sourcekit-lsp` | Selection only; no real-server run. |
| OCaml | `ocamllsp` | Syntax declaration-header extraction (Tree-sitter); no real-server run. |
| C, C++, C# | none configured | Tree-sitter symbol extraction fixtures only. |

A skip in the opt-in integration suite is an explicitly unverified capability, not a
passing check; CI runs the offline suite only.

## ⚡ Quick Start

1.  **Initialize a Project**
    Go to any coding project and run:

    ```bash
    codegraph init
    ```

    This detects languages, creates `.codegraph/config.toml`, seeds `.codegraph/.cgignore` from `.gitignore` when present, and registers the project. `init` is setup-only: run `codegraph build` to create the initial index.

    After initialization, CodeGraph uses `.codegraph/.cgignore` as the indexing policy. If you edit that file, rerun `codegraph build` to refresh the database.

2.  **Search for Symbols**
    Find functions, classes, or variables:

    ```bash
    codegraph search "authenticate"
    ```

3.  **Explore the Call Graph**
    See who calls a function:

    ```bash
    codegraph callers "authenticate"
    ```

    See what a function calls:

    ```bash
    codegraph callees "authenticate"
    ```

4.  **Check Health**
    Check configuration, index quality and effective LSP server availability (no servers are started):
    ```bash
    codegraph health
    ```

## 📖 Command Reference

| Command              | Description                                                     |
| :------------------- | :-------------------------------------------------------------- |
| `init`               | Initialize codegraph in the current directory.                  |
| `build`              | Update the index (incremental). Use `--force` for full rebuild. |
| `search <query>`     | Literal symbol-name substring search, with eligible text fallback. |
| `callers <symbol>`   | Find direct callers (one hop only).                             |
| `callees <symbol>`   | Find direct callees (one hop only).                             |
| `signature <symbol>` | Show stored signature information/documentation and availability. |
| `implementations`    | Find implementations of an interface/class.                     |
| `types <symbol>`     | Not implemented; exits nonzero in human and JSON modes.         |
| `projects`           | List all projects tracked in the global registry.               |
| `prune`              | Remove missing projects from the registry.                      |
| `health`             | Run diagnostics on the current project.                         |

Persistent flags, available on every command:

| Flag           | Description                                                                                      |
| :------------- | :----------------------------------------------------------------------------------------------- |
| `--json`       | Emit exactly one JSON envelope on stdout. Supported by `search`, `signature`, `callers`, `callees`, `implementations`, `types`, `health`, `stats`, `projects` and `build`. |
| `--lsp-stderr` | Forward raw language-server standard error instead of discarding it. Also set by `CODEGRAPH_LSP_STDERR`. |

### Search behaviour

`search` treats names as literal data: SQL `%`/`_`, regex punctuation and leading
hyphens do not become patterns or options. Put flags before `--` when a name starts
with a hyphen, for example `codegraph search --json -- '-option-like-name'`.

- `--exact` requires literal symbol-name equality, not qualified-name or method-pattern
  lookup. `--kind` and `--lang` apply to exact and substring symbol searches alike.
  Module/package declarations remain excluded unless `--kind=module` is requested.
- A stored miss falls back to literal text only when neither `--exact` nor `--kind`
  was requested. Otherwise the skip is explained on stderr and in JSON
  `metadata.search.skipped_tiers` (`tier`, `reason`); it is not an operational error.
- Text fallback uses the build scanner's supported files, default exclusions and
  `.codegraph/.cgignore`, including negations. It does not substitute ripgrep's
  `.gitignore` rules. Language filters use the scanner's stored language IDs:
  for example, `.js` is `typescript`, and `.tsx`/`.jsx` are `typescriptreact`.
- Existing case behaviour is preserved: stored substring search folds ASCII case
  (not general Unicode case), while exact name equality and text fallback are
  case-sensitive. Ripgrep configuration files cannot override the command's flags.
- `--limit` defaults to 20; zero means unlimited and negative values fail validation.
  Filters and file eligibility are applied before limiting results.

Text results remain `kind: match`, `source: ripgrep`, `origin: text` with context;
they are not symbol definitions and have no fabricated symbol ID. An empty eligible
file set needs no ripgrep process; eligible-file searches require `rg` on PATH.
Database reads do not rebuild or modify the index, and freshness remains unchecked.

### Signature information

`signature <symbol> [--lang=a,b]` reports stored information for matching functions,
methods and variables (including OCaml let-bindings). Available information is not a
promise of a complete signature: LSP `detail` is optional and can be partial. Syntax
extraction retains multiline declaration headers and known type annotations without
implementation bodies; it does not infer missing types or documentation.

JSON preserves the existing `signature` string and adds `documentation`,
`signature_status` and `documentation_status`. Each status is `available` when the
corresponding trimmed stored string is nonempty, otherwise `unavailable`. A partial
provider detail is still available content, not a completeness claim. Human output
also labels missing information explicitly. Neither output substitutes live source
text for the stored snapshot. Documentation is unavailable when the extractor did
not supply it; this command does not start a live LSP lookup.

Queries do not repair historical truncated signatures or rebuild the index. The next
explicitly requested ordinary `build` refreshes prior extractor output even when the
source bytes are unchanged. Existing format-2 indexes remain readable; freshness is
still unchecked, and a valid empty query remains a successful result.

### Call-query depth and unsupported types

`callers` and `callees` query one hop of the stored call graph. `--depth` defaults
to 1; explicit `--depth=1` has the same behavior. Other integer values fail with
`not_implemented` in JSON mode, before opening project state. Malformed depth
values fail with `invalid_arguments`. Human mode also exits nonzero.

`types` lookups are not implemented: every query exits nonzero, including
`--supertypes`, `--subtypes` and `--lang` combinations. JSON retains an empty
`results` array, `count: 0` and a `not_implemented` error. Neither rejection
initializes, rebuilds or modifies an index.

### JSON output

When snapshot metadata is available, `metadata.snapshot.quality` is `complete` or
`partial`. `partial` replaces `degraded`, including when reading existing indexes.
It describes indexing coverage, not freshness or whether the build succeeded.

Every `--json` invocation writes one envelope with the keys `command`, `query`, `count`, `results` and `errors`; warnings and progress go to stderr. A failure exits nonzero with one entry in `errors`, including argument and flag validation. `init`, `prune` and help have no JSON form and report `json_unsupported`. Query commands open the database read-only and report `database_missing` rather than creating one. `health` reports degraded state as `ok: false` records and exits 0.

Error codes added for the output boundary: `invalid_arguments`, `json_unsupported`, `cancelled` (interrupt or `SIGTERM`), `scan_failed`, `database_init_failed`, `index_failed`, and `command_failed` for an otherwise unclassified failure. `build` results may include `request_failed` (LSP requests that failed within a phase while the build fell back) and `cleanup_failed` (a server that had to be killed) diagnostic records.

### LSP time budgets

```toml
# .codegraph/config.toml
[lsp_timeouts]
request_seconds = 30           # each ordinary LSP request
shutdown_graceful_seconds = 5  # shutdown/exit before the server is killed
shutdown_force_seconds = 5     # waiting for a killed server to be reaped
```

Values must be positive. Server initialization keeps its own 30-second budget per attempt. These are safety bounds, not performance guarantees.

## 🤖 AI Agent Integration

CodeGraph exposes **Skills** that allow AI agents to use these tools directly.

### Usage with Claude / Gemini

1.  Copy the content of [`cc-skills/SKILL.md`](cc-skills/SKILL.md).
2.  Paste it into your AI session's system prompt or initial context.
3.  The agent will now know how to "Use search to find X" or "Trace the callers of Y".

The full skill, including troubleshooting guidance, is [`cc-skills/SKILL.md`](cc-skills/SKILL.md).

## 🏗️ Architecture

CodeGraph uses a **hybrid architecture**:

1.  **CLI**: Go-based entry point.
2.  **LSP Client**: Connects to language servers (std-io).
3.  **Indexer**: Extracts symbols and references.
4.  **Database**: SQLite (`.codegraph/graphs/codegraph.db`) stores the graph.
5.  **Registry**: Global JSON file (`~/.codegraph/registry.json`) tracks projects, updated atomically under a sibling lock.

## 📄 License

MIT
