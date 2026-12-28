# Headless queries

[← README](../README.md)

- [Golden fixtures](#golden-fixtures)

The same queries run without a server, a URI, or an open document:

```sh
luascript complete --json --profile p.json --context c.json --offset 42 hook.lua
luascript inline-completion --profile p.json --context c.json --offset 42 --trigger-kind 1 hook.lua
luascript hover --json --profile p.json --context c.json --offset 42 hook.lua
luascript signature-help --json --profile p.json --context c.json --offset 42 hook.lua
luascript diagnose --json --profile p.json --context c.json hook.lua
luascript code-actions --json --profile p.json --context c.json --offset 42 hook.lua
luascript semantic-tokens --profile p.json --context c.json hook.lua
luascript document-symbols --profile p.json --context c.json hook.lua
luascript definition --profile p.json --context c.json --offset 42 --uri script:/hook hook.lua
luascript references --profile p.json --context c.json --offset 42 --uri script:/hook --include-declaration hook.lua
luascript highlight --profile p.json --context c.json --offset 42 hook.lua
luascript prepare-rename --profile p.json --context c.json --offset 42 hook.lua
luascript rename --profile p.json --context c.json --offset 42 --uri script:/hook --new-name total hook.lua
luascript symbol-references --profile p.json --context c.json --uri script:/hook --set items --name pelt hook.lua
luascript symbol-at-position --profile p.json --context c.json --offset 42 hook.lua
luascript prepare-call-hierarchy --offset 42 --uri script:/hook hook.lua
luascript incoming-calls --offset 42 --uri script:/hook hook.lua
luascript outgoing-calls --offset 42 --uri script:/hook hook.lua
luascript folding-ranges hook.lua
luascript selection-ranges --offsets 42,97 hook.lua
luascript inlay-hints --type-hints --profile p.json --context c.json --start 0 --end 120 hook.lua
luascript format --insert-spaces --tab-size 2 hook.lua
luascript format-range --start 40 --end 120 hook.lua
luascript format-ranges --offsets 40,72,100,120 hook.lua
luascript format-on-type --offset 42 hook.lua
```

Standard output is the raw result on one line and nothing else: the LSP
`CompletionList`, `Hover`, or `SignatureHelp` (`null` when there is none), or the
ordered diagnostics array (`[]` when there are none). It is byte for byte the
`result` or `diagnostics` that `luascript lsp` sends a client that supports
snippets, inline completions, Markdown, parameter label offsets, nested
document symbols, and rename preparation. That client does not ask for related diagnostic information
or versioned document changes.
JSON is the only output, so `--json` is optional.

`inline-completion` prints an array of inline items (`[]` when there is no
preview). Pass `--trigger-kind 1` for an explicit request or `--trigger-kind 2`
for an automatic request. To preview an extension of a selected completion,
pass `--selected-start` and `--selected-end` as byte offsets together with
`--selected-text`.

The other queries print `SemanticTokens`, a `DocumentSymbol` array, a
`Location` or `null`, a `Location` array, a `DocumentHighlight` array, and a
`WorkspaceEdit` with `changes`, or `null` when the new name is the current one.
`prepare-rename` prints `{range, placeholder}` or `null`.
A query whose result names the document takes `--uri`, an opaque name that is
copied into the result and never read. A rename the analysis rejects, a symbol
set the profile does not declare, and a missing required flag are invalid input.

`symbol-at-position` prints the same object as `luascript/symbolAtPosition` or
`null`, using `--offset` to place the cursor.

`code-actions` prints the `CodeAction` array (`[]` when there is none) for a
cursor at the offset: the [quick fixes](language-server.md#quick-fixes) for the diagnostics the
source has there now. Their `edit.changes` entries name the document by
`--uri`. Applying an edit is the caller's job.

The call hierarchy queries take a cursor at the declaring name or at a
resolved call. `prepare-call-hierarchy` prints an array with the selected item.
`incoming-calls` and `outgoing-calls` print the direct call groups for that item,
or `[]` when there are no edges. All three print `null` if the cursor has no
named target. Headless items omit the opaque LSP session data. In Go, the
corresponding methods on `analysis.SemanticView` are `PrepareCallHierarchy`,
`IncomingCalls`, and `OutgoingCalls`.

The `format` queries print a `TextEdit` array in the one
[fixed style](formatting.md), `[]` when nothing changes or the source is
incomplete. They never rewrite the file.

`--profile` and `--context` are optional and name files; without them the
default profile and the empty context apply. The source is a path or `-` for
stdin. `--offset` is a zero-based UTF-8 byte offset into the source as given,
CRLF included, and the end of the source is a valid offset.

| Exit status | Meaning |
|---|---|
| 0 | The query ran. Findings, `null`, and `[]` are all successful answers, and incomplete or invalid Lua is analyzed like any other text. |
| 2 | Invalid input: usage, an offset outside the source or inside a UTF-8 sequence, a profile or context that does not validate, source that is not UTF-8, or source over 4 MiB. |
| 1 | Operational failure, such as a file that cannot be read or a closed output. |

On a failure stdout is empty and stderr holds one line. Source over the active
source limit is not analyzed or truncated: `diagnose` prints its single
`source-limit` diagnostic, and a query at an offset exits 2, where the language
server answers `null` next to that published diagnostic. The server's transport
limits on diagnostics per document and on result bytes do not apply here.

In Go, `pkg/headless` is the same thing: `headless.Queries()` lists the
queries, and `query.Answer(headless.Input{Source, Offset, URI, Arguments, Context})`
returns the JSON. Each query only encodes the value `pkg/analysis` returns, and
the command line derives its subcommands from that list. A query declares what
it needs beyond the source in `Query.Cursor`, `Query.URI`, and
`Query.Arguments`, and each declared argument is one flag of the subcommand and
one member of a fixture's `arguments`.

## Golden fixtures

`pkg/headless/parity` publishes golden fixtures and replays them through the Go
API, a command line, and a language server over stdio, comparing full JSON
values with array order intact. A fixture is a directory:

```text
profile.json   host profile v1
context.json   document context v1
source.lua     UTF-8 source; a query at a cursor marks it with one ▮ (U+25AE)
case.json      {"schema_version":1,"query":"complete","expected":"expected.json"}
               plus "arguments":{"newName":"total"} for a query that declares arguments
expected.json  the expected raw result
```

The marker is removed before analysis, and its place gives both the byte offset
and the LSP position. The published fixtures live in
[`pkg/headless/parity/fixtures/v1`](../pkg/headless/parity/fixtures/v1/README.md),
which lists them and the commands that reproduce each one, and they are embedded
as `parity.Published()` so another module can replay them against its own
binary:

```go
cases, err := parity.LoadAll(parity.Published(), parity.PublishedVersion)
launch := parity.Binary("/path/to/luascript")
for _, fixture := range cases {
	err := parity.Verify(fixture, parity.Go(), parity.CommandLine(launch), parity.StdioServer(launch))
}
```

`parity.LoadAll(os.DirFS(root), ".")` loads a host's own fixtures in the same
layout.

```sh
go test -count=1 ./pkg/headless/parity                             # Go API and an in-process server
go test -count=1 ./pkg/headless/parity -luascript /abs/path/binary # and that binary's subcommands and `lsp`
go test -count=1 -run Fixtures ./cmd/luascript                     # all three, and a freshly built binary
```
