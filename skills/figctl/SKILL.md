---
name: figctl
description: Use figctl to inspect Figma designs, implement screens from Figma URLs, export assets and design tokens, or compare local PNG screenshots with a visual diff. Use for Figma design-to-code tasks and figctl commands; local image comparisons need no Figma account.
allowed-tools: Bash(figctl:*)
---

# figctl

figctl is a shell CLI for reading Figma designs and comparing local screenshots.
It returns design data and files for implementing a design in the codebase.

## Setup

Check `figctl version`. If missing, use the project's installation method or
`npm install -g figctl` (macOS, Linux, Windows). Installing this
skill does not install the CLI. Stale-skill and token-expiry hints name their fix.

For Figma API commands, run `figctl auth status` and check the selected account.
If authentication is missing, have the user run `figctl auth login <name>` with
its hidden prompt, or supply credentials through their secret manager using
`FIGMA_TOKEN` or `--token-file`. Never put a token in chat, logs, or arguments.
`figctl diff`, `schema`, and `skill print` need no credentials or network.

## File and node references

Read `.figctl.yaml` if present. `<ref>` accepts a configured file name, a key,
a Figma URL, or no argument when a default file is configured:

```sh
figctl file tree design-system
figctl node context --node 2:2
figctl file tree "https://www.figma.com/design/KEY/App?node-id=2-2"
```

Paste URLs as given: `node-id=1-2` becomes the default `--node 1:2` automatically.
`--node` also accepts `1:2`, `1-2`, or a URL. An unknown configured name lists
valid names in the error.

## Choose the smallest read

| Need | Command |
| --- | --- |
| Locate a frame | `file find <ref> --name "Login*" -o md` |
| Read layout without files | `node inspect <ref> --node <id> --depth 2 -o md` |
| Build from an agreed frame without new assets | `node context <ref> --node <id> --preset implement -o md` |
| Include assets and designer discussion | `node context <ref> --node <id> --preset full -o md` |
| Read one discussion from a ticket | `comments list <ref> --thread <comment-id> -o md` |
| Check local cache availability | `cache status -o table` |
| Compare screenshots | `diff --manifest render.json implementation.png --out diff.png --json` |

Keep shell calls simple. Batch supported node ids with repeated `--node` rather
than shell loops. If a permission checker rejects a compound command, split it
into separate calls in the current checkout; do not bypass the checker.

## Implement a design

1. Orient with a shallow outline or search to find the relevant frame.
   ```sh
   figctl file tree "<url>" -o md
   figctl file find "<url>" --name "Login*"
   ```
   When Figma will not return a large file whole, a search without `--node`
   or `--page` reaches only the top level of pages not searched before. It
   exits 6 with `truncated: true` and lists those pages in `hints`; an empty
   `data` there is not "no match". Search the likely pages with
   `--page <page id>`. Each page is one request, cached for later searches.
2. Get a compact layout, styles, tokens, components, measurements, and 1x
   screenshot from the agreed frame. Use the full preset when assets or
   designer discussion are needed.
   ```sh
   figctl node context "<url>" --node 2:2 --preset implement -o md
   ```
   Read the PNG at the reported absolute path with an image tool before coding.
   Check `sections`: skipped or failed is different from an empty successful
   read. The implementation preset skips assets and comments; designer intent
   remains unchecked. Use `--preset full --screenshot-scale 1` to include them.
   Full context caps collaboration reads at `--extras-timeout` (default 5s),
   within the remaining `--timeout`; `--refresh` bypasses their one-minute cache.
   Use `--depth`, `--max-nodes`, `--no-assets`, `--no-comments`, `--no-screenshot`,
   or `--no-css` to reduce work when those results are unnecessary.
3. Implement using existing codebase conventions and the reported tokens.
4. Capture the implementation at the same viewport, crop, and device scale.
   Reuse the context screenshot as `design.png` below; use its actual path.
   ```sh
   figctl diff design.png implementation.png --out diff.png --max-diff-ratio 0.01 --json
   ```
   Exit 7 is a completed comparison with `data.passed: false`, not an API error.
   Read the diff image, fix visible differences, and compare again. Do not
   increase tolerances just to pass. For capture preparation, settings, and
   shell exit handling, run `figctl skill print --file workflows -o md`.
5. Export design tokens when the project needs them.
   ```sh
   figctl tokens export design-system --format css --out ./src/styles
   ```

To render separately, use `figctl render "<url>" --scale 1 --out ./design`
and take the PNG path from its manifest (2x PNG by default). With one node,
`--out x.png` writes exactly `x.png`; `--width 390` (or `--height`) picks the
scale that matches a capture's pixel size instead of guessing one.
`diff` accepts equal-sized PNGs up to 16 million pixels each; it never resizes
inputs. The example accepts 1% mismatched pixels; the default accepts none.
The mismatch ratio measures pixel differences, not overall design quality.

## Output and errors

Output is JSON when piped and a table on a terminal. Prefer `-o md` for reading
`node context`, `node inspect`, and `file tree`; use `--json` for scripts.
Success responses wrap the payload in `data`:

```json
{"schemaVersion":1,"command":"node.context","profile":{"name":"acme"},
 "file":{"key":"KEY","name":"App","version":"123"},"data":{},
 "truncated":false,"nextCursor":null,"hints":[]}
```

Read `hints`: they explain degradation, truncation, and useful next steps.
Keep stderr for real warnings; a `file_variables:read` plan limit warns once.
`--fields a,b` selects top-level keys of `data`; it does not trim nested arrays.
`file find` and `comments list` return `data` as an array, not an object with
`matches` or `comments`. Comment `user` is a string. Context layout is under
`data.nodes[].inspect.layout`. Read the schema before writing a parser.
 `--limit` and `--cursor` page
lists; continue when `nextCursor` is non-null.

`tokens export` also prints an envelope. Use `--out tokens.json` for a DTCG file;
redirecting stdout saves the wrapper, not a file a token consumer can read.

| Exit | Meaning |
| --- | --- |
| 0 | success |
| 1 | runtime or API error |
| 2 | usage or invalid image input |
| 3 | auth error |
| 4 | file, node, or local path not found |
| 5 | rate limited |
| 6 | partial success: keep `data`, inspect `data.failures` (`file find`: the unsearched pages in `hints`) |
| 7 | image mismatch: keep `data`, `data.passed` is false |

In JSON mode, errors carry `error.code` and `error.hint` on stdout. Exit 6 and
7 retain their usable result envelope; do not discard it or retry whole batches.

| Code | Response |
| --- | --- |
| `USAGE` | Correct arguments or image inputs; follow the hint. |
| `AUTH_MISSING`, `AUTH_INVALID`, `AUTH_SCOPE` | Have the user log in with a valid token and the required scopes. |
| `NOT_FOUND`, `FORBIDDEN` | Check the file or node id, local path, and account; follow profile hints. |
| `RATE_LIMITED` | Wait `retryAfterSeconds`, then reuse cached results. |
| `PLAN_REQUIRED` | Use styles and `variables infer` instead of the Enterprise endpoint. |
| `RENDER_FAILED` | Check for a hidden or empty node; choose a renderable frame. |
| `IMAGE_MISMATCH` | Inspect the comparison data and diff image; fix visible differences. |
| `IMAGE_IO` | Fix local file access or output directory; no Figma login is needed. |
| `NETWORK` | Retry once. |
| `INTERNAL` | Report the failure; do not retry in a loop. |

## Request budget

Figma file, node, and render endpoints are Tier 1: as few as 10 requests per
minute on paid seats and 20 per month on view seats. Reuse the cached document
and screenshots. Document reads can still validate freshness; context may need
optional endpoints and uncached assets. Large files can fall back to per-node
requests. Inspect `hints` rather than assuming every repeated call is free.

- Start shallow (`file tree` defaults to depth 2), then narrow the subtree.
- Batch node ids in one command (`--node a,b,c`); `--depth` sets inspection detail.
- Run commands one at a time: parallel processes queue for the shared rate
  limit, so `&` adds no speed.
- Avoid `--refresh` and `--no-cache` unless fresh data is needed.
- `figctl cache status` returns file summaries. Individual entries need
  `--details --file KEY`; `--limit` and `--cursor` bound those entries.
- After a whole-file network failure, targeted reads are preferred for two
  minutes for that file/version. Use `--refresh` to retry whole-file retrieval.
- Local `diff` spends no API requests.

## Tokens and measurements

A value's `token` has three distinct states:

- `{"name":"color/brand/500"}`: use that token in code.
- `{"variableId":"...","unresolved":true}`: a binding exists, but its name
  is unavailable. Map to an existing codebase token and explain the mapping;
  `figctl variables infer <ref>` can recover usage and resolved values.
- `null`: the value is unbound. Use the literal value; do not invent a token.

`variables list/get` need Enterprise and `file_variables:read`. On `AUTH_SCOPE`
or `PLAN_REQUIRED`, use `variables infer`; its names are derived from values,
not the designer's names. Token export degrades to styles and reports hints.

`node context` includes Dev Mode `measurements`. Prefer these explicit spacing
decisions over estimated gaps. `freeText` is the designer's override when set.

## Accounts and schemas

Profile selection: `--profile`, `FIGCTL_PROFILE`, `FIGMA_TOKEN` (implicit `env`
profile), `.figctl.yaml`, then the user default. `--token-file` overrides the
credential source. Check `auth status` before reading a client's file.

Never guess payload fields. `figctl schema node.context`, `figctl schema diff`,
and `figctl schema envelope` print their JSON Schemas; `figctl schema` lists them.

Figma writes such as comments and dev resource links require the user's request
or approval; implementing a design alone does not authorize them.

## Reference

Read only the reference needed for the task:

| Need | Reference |
| --- | --- |
| Command flags and examples | [reference/commands.md](reference/commands.md) |
| Output field shapes | [reference/output-schemas.md](reference/output-schemas.md) |
| Token exports, visual comparisons, version comparisons, accounts, or linking Storybook | [reference/workflows.md](reference/workflows.md) |

`figctl <cmd> --help` describes flags and examples. `figctl skill print --file
workflows -o md` prints recipes when reference files are unavailable.
