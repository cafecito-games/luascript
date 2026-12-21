# Headless query fixtures, layout version 1

Each directory here is one golden fixture: a query, its inputs, and the result
that the Go API (`pkg/headless`), the `luascript` subcommands, and `luascript lsp`
must all return. The package documentation of `pkg/headless/parity` defines the
layout; in short:

| File | Content |
|---|---|
| `profile.json` | Host profile, schema version 1 |
| `context.json` | Document context, schema version 1 |
| `source.lua` | UTF-8 source. A query at a cursor holds the marker `▮` (U+25AE) exactly once; `diagnose` holds none. |
| `case.json` | `{"schema_version":1,"query":"<name>","expected":"expected.json"}` and nothing else |
| `expected.json` | The expected raw result as one JSON value |

`query` is `complete`, `hover`, `signature-help`, `diagnose`, or `code-actions`.
The marker is removed before analysis. Its byte offset is the `--offset` of the command line,
and the same place in zero-based lines and UTF-16 code units is the position of
the language server request. Results are compared as JSON values: whitespace
and the order of object members do not matter, the order of every array does.

A language server gets the same result when its client announces snippet
support, Markdown, and parameter label offsets
(`headless.ClientCapabilities()`), opens the source, and pushes the context with
`luascript/setDocumentContext`. A `diagnose` fixture expects the `diagnostics`
array of the last publication for the document.

A `code-actions` fixture expects the `CodeAction` array for a cursor at the
marker. Every interface names the document `luascript-fixture:/<directory>`:
the command line takes it as `--uri`, and it is the URI the language server
client opens. That client asks about the empty range at the marker and sends
every diagnostic of the source in `context.diagnostics`, which is what the
`diagnose` query prints for it.

Sources are stored byte for byte (`.gitattributes` disables line-ending
conversion here); two fixtures use CRLF on purpose.

## Fixtures

Unless noted, the profile and context are the examples of the language server
contract, `pkg/analysis/examples/profile.json` and `context.json`.

| Fixture | Query | What it pins down |
|---|---|---|
| `advance-offered-at-level-3` | complete | `hunt:▮` offers `advance` at level 3 |
| `advance-absent-at-level-2` | complete | The same source offers nothing at level 2 |
| `advance-call-unavailable-at-level-2` | diagnose | An existing `hunt:advance()` is `unavailable` at level 2 |
| `take-first-argument-completion` | complete | In `bag:take(▮`, `items.pelt` ranks first and carries Wolf Pelt |
| `take-first-argument-signature` | signature-help | `bag:take(▮` selects `item` |
| `take-count-after-comma-signature` | signature-help | After the comma, `count` is active |
| `return-ranks-pages-first` | complete | `return ▮` ranks the `pages` symbols first |
| `option-equality-ranks-options-first` | complete | `option == ▮` ranks the `options` symbols first |
| `player-members-with-missing-end` | complete | `ctx.player.▮` offers `bag` although an `end` is missing |
| `missing-end-compile-error` | diagnose | That incomplete source reports the compiler's own error |
| `helper-forbidden-effect` | diagnose | A local helper calling `bag:take` through its argument is a `forbidden-effect` for `on_notice` and allowed from `on_option_chosen` |
| `items-declared-no-diagnostics` | diagnose | `items.pelt` with the example context: an empty array |
| `items-emptied-unknown-symbol` | diagnose | The same source after the context replaces `items` with an empty list: `unknown-symbol` |
| `symbol-typo-suggestion` | diagnose | `items.pelte` underlines `pelte` and suggests `pelt` |
| `excluded-globals-completion` | complete | Globals without the excluded `coroutine` |
| `excluded-math-members-completion` | complete | `math.▮` without `random` and `randomseed` |
| `excluded-builtins-diagnosed` | diagnose | `coroutine.create` and `math.random` in source are `unavailable` |
| `take-hover` | hover | Markdown hover with a precise range |
| `keyword-hover-null` | hover | Nothing resolves on a keyword: `null` |
| `outside-call-signature-null` | signature-help | Outside a call: `null` |
| `emoji-before-cursor-completion` | complete | A non-BMP character before the cursor on its line |
| `emoji-before-cursor-crlf-hover` | hover | The same with CRLF line endings |
| `emoji-before-diagnostic-crlf` | diagnose | A diagnostic range after an emoji with CRLF line endings |
| `entry-snippets-at-end-of-file` | complete | `function npc.▮` at the end of the source offers the entry snippets |
| `code-action-symbol-typo` | code-actions | On `items.pelte`, one quick fix replaces `pelte` with `pelt` |
| `code-action-emoji-before-typo-crlf` | code-actions | A method typo after non-BMP characters with CRLF: the edit covers only `tkae` |
| `code-action-typo-without-suggestion` | code-actions | An unknown symbol with no close name: an empty array |
| `code-action-cursor-off-the-typo` | code-actions | A cursor elsewhere on the line of a typo: an empty array |
| `code-action-missing-entry` | code-actions | Every entry required: the missing hook is inserted before `return npc` with its parameters |
| `code-action-missing-entries-after-emoji-crlf` | code-actions | Every entry required: one fix per missing entry, CRLF and the indentation of the return kept |
| `code-action-missing-entry-two-returns` | code-actions | Every entry required: two returns leave no single insertion point, so an empty array |
| `default-profile-string-members` | complete | The default profile and empty context: `string.▮` |
| `default-profile-unknown-global` | diagnose | The default profile and empty context: `unknown-global` |

## Reproducing

From the repository root:

```sh
# Every fixture through the Go API and a language server in the test process.
go test -count=1 ./pkg/headless/parity

# The same, and through the subcommands and `lsp` of a built binary, each run
# as a separate process. The path must be absolute.
CGO_ENABLED=0 go build -o /tmp/luascript ./cmd/luascript
go test -count=1 ./pkg/headless/parity -luascript /tmp/luascript

# Go API, command line and stdio language server in one process, and then a
# binary the test builds itself.
go test -count=1 -run Fixtures ./cmd/luascript
```

One fixture by hand, with any `luascript` on the path. `perl` removes the
marker and finds its byte offset without touching any other byte:

```sh
cd pkg/headless/parity/fixtures/v1/take-hover
offset=$(perl -0777 -ne 'print index($_, "\xe2\x96\xae")' source.lua)
perl -0777 -pe 's/\xe2\x96\xae//' source.lua |
  luascript hover --json --profile profile.json --context context.json --offset "$offset" -
```

A `diagnose` fixture has no marker, so its source is read as it is:

```sh
cd pkg/headless/parity/fixtures/v1/helper-forbidden-effect
luascript diagnose --json --profile profile.json --context context.json source.lua
```

Either prints the value in `expected.json` on one line.

## Changing a fixture

Add a directory with the four input files and an `expected.json` holding
`null`, or edit an existing one, then write the expected results from the Go API
and review the diff:

```sh
go test -count=1 ./pkg/headless/parity -run TestPublishedFixturesAgreeAcrossInterfaces -update
```

`-update` only rewrites `expected.json`; the run still fails if the language
server disagrees with what was written.
