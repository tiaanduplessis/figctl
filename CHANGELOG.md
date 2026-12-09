# Changelog

All notable changes to this project are documented here.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

The JSON output contract is versioned separately by the `schemaVersion` field in
every envelope. Within one `schemaVersion` only additive changes are made; a
breaking change to any command's output bumps it and is listed here as a
breaking change.

## [Unreleased]

## [0.3.0] - 2026-12-09

### Added

- `render --width` and `--height` compute the scale from the node's rendered
  size, so the image comes out at a given pixel width or height.
- Parallel figctl processes for one profile now queue for Figma's per-tier
  rate limits through a lock file in the cache directory, instead of all
  receiving 429. A 429 holds the tier for every process until its
  `Retry-After`.
- `figctl version` and `figctl auth status` hint when an installed figctl skill
  is older than the binary, naming its path and the `figctl skill install`
  command that updates it. Other commands check at most once a day. Installed
  skills now record the figctl version in their ownership comment; the check
  only reads them.
- `compare` is an alias for `diff`, and `whoami` an alias for `me`.
- `auth login` and `profile add` ask for the token expiry date after the hidden
  token prompt. Figma's API does not report token expiry, so the date comes
  from the user. `auth status` adds `expiresAt`, and every command hints when
  the token expires within 14 days (was 7, and only `auth status` and
  `profile` commands).
- `diff <expectedDir> <actualDir>` compares directories of PNGs paired by
  relative path in one call, with a summary and per-pair results
  (`diff.batch`). It exits 7 when a pair fails and 6 when a pair is missing or
  unreadable; `--out` names a directory of diffs.
- `diff` reports `bounds` and up to 8 `regions` of mismatched pixels.
  `--ignore x,y,w,h` (repeatable) masks regions expected to change.
- `diff --background <hex|auto>` flattens transparency before comparing, so a
  transparent Figma render can match an opaque browser capture. The default
  stays the checkerboard.
- `diff --crop` and `--crop-expected x,y,w,h` compare a region of either image.
- `-o plain` and table output of `diff` end with `bounds` and a note column.

### Changed

- `render --out login.png` writes exactly `login.png` when one node is
  rendered, instead of creating a `login.png/` directory. Several nodes with a
  file name, or an extension that disagrees with `--format`, is a `USAGE`
  error. An existing directory keeps directory behaviour.
- `--node` accepts comma-separated ids (`--node 1:2,3:4`) on every command
  that takes several nodes. Single-node commands reject a list.
- A `Retry-After` longer than a minute is reported as `RATE_LIMITED` at once,
  with its real value in `retryAfterSeconds`, instead of being capped at 60
  seconds and retried.
- The missing `file_variables:read` scope and the Enterprise variables plan
  limit are warned about on stderr once per profile. Later runs keep a short
  `Plan limit:` entry in `hints` and leave stderr for real warnings.
- `diff` of images with different sizes is a completed comparison (exit 7,
  `passed: false`, `sizeMismatch` with a suggested crop) instead of a usage
  error (exit 2).

### Fixed

- `file find` no longer reports an empty, complete result on a file Figma
  will not return whole. `--page` now fetches and searches the whole page.
  Without `--page` or `--node`, pages already fetched are searched in full
  and the rest only to their top level nodes. Those pages are listed in
  `hints`, `truncated` is true, and the command exits 6.
- The large-file hint now gives the real reason the whole document was not
  used: Figma refused it, the fetch failed or timed out, or the file is above
  `--max-file-mb`. Node-not-found errors on such files suggest a
  page-scoped search instead of a whole-file search.

### Security

- figctl now requires Go 1.27.4, which fixes GO-2026-6859, an HTTP/1 server
  crash in `net/http` reported by `govulncheck`. Building a version that
  includes this change with Go 1.27.1 to 1.27.3 selects Go 1.27.4 or later
  automatically under the default `GOTOOLCHAIN=auto`, so the binary no
  longer embeds the vulnerable standard library.

## [0.2.0] - 2026-10-27

### Added

- Compact `node context --preset implement` with a 1x screenshot and explicit
  complete/skipped/failed section states; full bundles bound collaboration
  reads with `--extras-timeout` and reuse them for one minute independently of
  the design version. `--refresh` bypasses that cache; writes invalidate it.
- Comment thread selection by parent or reply id, resolution/date filtering,
  and bounded `--limit`/`--cursor` output.
- Actual raster dimensions, design bounds, and authored background metadata in
  render/context captures. Offline `diff --manifest` selects their exact paths
  and retains file/version/node provenance without changing comparison rules.

### Changed

- Cache status defaults to file summaries with `entryCount` and empty `entries`
  arrays. Use `--details` for paginated entries and `--file`/`--profile` to filter.
- Whole-document network failures prefer targeted requests for two minutes at
  the same file stamp, instead of repeating the slow attempt on every command.
- Agent recipes document actual payload fields, simple batched commands, and
  partial-result handling; generated references stay synchronized with schemas.

## [0.1.2] - 2026-10-27

### Changed

- Refresh the agent skill for visual comparisons, screenshot reuse, offline
  diff handling, token exports, account selection, and API request budgets.
  Keep discovery descriptions consistent across agent formats and document
  skills.sh installation, updates, and publication.

## [0.1.1] - 2026-09-12

### Security

- Refuse authenticated API redirects to another origin, preventing the Figma
  token from being forwarded to a different host, port, or scheme.

## [0.1.0] - 2026-09-12

First public release. Output contract `schemaVersion` 1.

### Added

- `figctl diff` compares two local PNG screenshots without credentials, reports
  mismatch counts and ratios, and optionally writes a visual diff. Color
  tolerance, allowed mismatch ratio, and anti-aliasing inclusion are configurable.
  Completed comparisons above the limit exit 7 and retain the result envelope
  with `data.passed: false`. Includes a command schema and agent workflow guidance.

- `make spec-check` compares the Figma OpenAPI version pinned in
  `internal/figma/spec.go` with the one Figma publishes, and fails when they
  differ. The response types are hand-written, so the pin records which spec
  version they were reviewed against.

- **Discovery.** `file info` (name, pages, version, editor type, role,
  branches), `file tree` (sparse outline with ids, types, positions, sizes,
  child counts, and component, instance, hidden, auto-layout, export, and dev
  status flags; filters by node, page, depth, type, name, and visibility),
  `file find` (name glob, node type, and text search with the ancestor path of
  each hit), `file get` (raw Figma JSON, projected with `--fields`, `--depth`,
  `--geometry`, and `--plugin-data`).
- **Inspection.** `node inspect` returns a normalized model: auto layout and
  grid layout in CSS terms (row, column, wrap, grid; gap, padding, justify,
  align, fixed/hug/fill sizing), fills as hex and rgba with gradients as CSS,
  strokes, corner radius, effects as `box-shadow` and `filter`, typography with
  line height in px and unitless and per-run overrides for mixed text, component
  and variant information for instances, and every bound variable or style as a
  named token. Unbound values report `"token": null`. `--css` adds a flat CSS
  declaration map, `--web` adds the `var(--name)` form, `--interactions` adds
  prototype interactions.
- **`node context`**, the one-call bundle for implementing a node: the model at
  depth 4, a PNG screenshot on disk, SVG exports of icon-like layers, downloaded
  raster image fills, only the tokens the subtree uses, component and variant
  definitions of every instance, comments pinned on the node or its children,
  and dev resource links. Budget flags `--depth`, `--max-nodes`,
  `--no-screenshot`, `--no-assets`, `--no-comments`, `--no-css`.
- **Rendering and assets.** `render` to PNG, JPG, SVG, or PDF with scale, SVG
  options, absolute bounds, and contents-only control; requests batched per
  format and scale. `assets list` and `assets export` discover export-marked
  layers, icon-like nodes, and raster image fills, write deterministic file
  names and a `manifest.json`, and offer SVG cleanup (`--svg-strip-ids`,
  `--svg-strip-dimensions`, `--svg-current-color`) with no Node dependency.
- **Design tokens.** `tokens export` in DTCG 2025.10, Style Dictionary (the same
  bytes), CSS custom properties, a Tailwind theme module, and figctl's flat
  JSON. Mode strategies `default`, `separate`, and `select`; name cases `kebab`,
  `camel`, `snake`, and `none`; filtering by collection, source, hidden, and
  remote. Figma concepts DTCG cannot express (radial and angular gradients,
  image paints, blur effects, layout grids, mode sets, scopes, code syntax) are
  recorded under `$extensions.com.figma` with an explanatory `$description`
  rather than dropped. `tokens resolve` resolves one variable or style across
  modes and shows the alias chain.
- **Library data.** `variables list|get` (Enterprise), `styles list|get` for
  files and team libraries with values joined from the style nodes,
  `components list|get` with `componentPropertyDefinitions` and variants,
  `comments list|add`, `versions list`, `devresources list|add|update|remove`,
  `projects list|files`, `folders list|files`.
- **Profiles.** One named account per client, with the token in the OS keychain
  and a 0600 file fallback. `profile add|list|use|show|remove`,
  `auth login|logout|status|scopes`, and `init` to write a committable
  `.figctl.yaml`. Selection order: `--profile`, `FIGCTL_PROFILE`, `FIGMA_TOKEN`,
  the nearest `.figctl.yaml`, the user default. `auth status` reports which was
  chosen and why; every envelope carries the profile it ran as. Token expiry
  dates recorded at login are warned about within seven days.
- **Caching.** The whole file document is fetched once per version and cached
  under `$XDG_CACHE_HOME/figctl/<profile>/<fileKey>/`, so `tree`, `find`,
  `get`, `inspect`, and `context` cost one Tier 1 request between them. Cache
  validity is checked against `last_touched_at` from the Tier 3 file meta
  endpoint at most once per TTL. Renders and downloads are cached by node,
  format, scale, and version. `--refresh`, `--no-cache`, `--file-version`,
  `--max-file-mb`, and `cache status|clear`.
- **Rate limit handling.** 429 and 5xx retried up to three times honouring
  `Retry-After`, otherwise exponential backoff with jitter capped at 8 seconds.
  `X-Figma-Plan-Tier`, `X-Figma-Rate-Limit-Type`, and `X-Figma-Upgrade-Link`
  captured and surfaced in the error envelope and in `--verbose`.
- **Output contract.** JSON when stdout is not a terminal, a table when it is;
  `--json`, `-o md`, `-o plain`. A stable envelope with `schemaVersion`,
  `command`, `profile`, `file`, `data`, `truncated`, `nextCursor`, and `hints`.
  A stable error envelope with `code`, `message`, `hint`, `retryAfterSeconds`,
  `httpStatus`, and `details`. Exit codes 0, 1, 2, 3, 4, 5, and 6 (partial
  success). Error codes `USAGE`, `AUTH_MISSING`, `AUTH_INVALID`, `AUTH_SCOPE`,
  `NOT_FOUND`, `FORBIDDEN`, `RATE_LIMITED`, `PLAN_REQUIRED`, `RENDER_FAILED`,
  `PARTIAL`, `NETWORK`, `INTERNAL`. `--fields` projection, `--limit` and
  `--cursor` pagination.
- **`schema`** prints the JSON Schema of any command's `data`, and
  `schema envelope` the wrapper, so field names never have to be guessed.
- **Reference parsing.** `<ref>` accepts a file key or any Figma URL (design,
  file, board, proto, branch). A `node-id=1-2` in a URL is converted to `1:2`
  and used as the default `--node`.
- **Agent skills.** `skill install|print|uninstall` writes the figctl skill for
  Claude Code, Cursor, GitHub Copilot, Codex, or a generic `AGENTS.md`, with
  ownership markers so re-installing is idempotent and hand-written files are
  never clobbered. Reference files are generated from the command tree.
- **Distribution.** GoReleaser builds static binaries for macOS, Linux, and
  Windows on amd64 and arm64. Planned install channels: release archives, an
  install script that verifies checksums, an npm wrapper (`npx figctl`) that
  pins a version per project, and `go install`. The release workflow signs
  checksums with cosign.
- **Documentation.** README, generated `docs/commands.md`, and guides for
  agents, design tokens, caching, and profiles.
- `completion` for bash, zsh, fish, and powershell.

### Fixed

- Installation fails when checksums cannot be verified or available signature
  verification cannot complete, and preserves the existing binary if its
  replacement cannot run.
- The npm package includes the MIT license and supports an explicit
  `FIGCTL_BINARY` override after skipping the download.

- `figctl schema` now declares the fields that are printed as `null` as
  nullable. Reflection mapped a pointer to its element type alone, so the
  published schema promised an object or a string where the CLI prints `null`:
  `profile`, `file`, and `nextCursor` on every envelope, and the `token` of a
  fill, stroke, gradient stop, effect, and radius, and the entries of the
  layout and text `tokens` maps, all of which are documented as null when the
  value is not tokenized. The payloads are unchanged; only the schema was
  wrong.

### Known limitations

- Variables require an Enterprise plan with a full seat and the
  `file_variables:read` scope. Elsewhere `variables list` fails with
  `PLAN_REQUIRED` and `tokens export` exports styles only, reporting it in
  `hints`.
- `version --check` queries GitHub for the latest release and reports a
  `checkError` when none is published or the feed is unavailable. figctl never
  checks for updates on its own.
- Code Connect mappings are not exposed by the Figma REST API, so `node inspect`
  cannot name the code component of an instance. Dev resources and component
  documentation links are the available substitute.
- Writing to Figma is limited to `comments add` and
  `devresources add|update|remove`. FigJam and Slides content, webhooks, and
  admin endpoints are out of scope.
- Files whose document exceeds `--max-file-mb` are not cached whole; those
  commands fall back to `depth=2` or per-node requests and say so in `hints`.

[Unreleased]: https://github.com/tiaanduplessis/figctl/compare/v0.3.0...HEAD
[0.3.0]: https://github.com/tiaanduplessis/figctl/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/tiaanduplessis/figctl/compare/v0.1.2...v0.2.0
[0.1.2]: https://github.com/tiaanduplessis/figctl/compare/v0.1.1...v0.1.2
[0.1.1]: https://github.com/tiaanduplessis/figctl/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/tiaanduplessis/figctl/releases/tag/v0.1.0
