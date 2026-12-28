# Language server

[← README](../README.md)

- [Contributors](#contributors)
- [Quick fixes](#quick-fixes)

[Set up LuaScript in VS Code](vscode.md) to get completions, diagnostics,
navigation and formatting in `.lua` files, with an optional host profile.

`pkg/lsp` serves those queries and the diagnostics over LSP 3.17 on two
streams. The stock binary runs it on stdin and stdout, and a host binary runs
the same server with its own profile.

```sh
luascript lsp                          # the live sandbox, no host declarations
luascript lsp --profile profile.json   # a host profile read once, before serving
```

```go
server, err := lsp.NewServer(lsp.Options{Profile: profile, Version: version, Commit: commit})
err = server.Serve(ctx, os.Stdin, os.Stdout)
```

The server is offline by construction. It reads its input stream and the one
profile file it is told to read, and writes protocol messages to its output
stream. It never resolves a URI to disk, discovers configuration, writes a
file, starts a process, opens a connection, or runs Lua. A URI is an opaque
name, so `uzirworld-script:/wolf-hunt` works like any `file:` URI. The client
owns draft text. LuaScript reserves the `luascript-api:` scheme for generated
declarations. Logs go to stderr.

- **Identity.** The initialize result carries `serverInfo.name` and
  `serverInfo.version`, and `capabilities.experimental.luascript` holds the
  build `commit` with the `profileVersions` and `contextVersions` it reads. The
  version and commit are the ones `luascript describe --json` reports.
- **Profile.** `--profile` names a file. A dash is refused, because stdin
  carries the protocol. A profile that cannot be read or does not validate fails
  the `initialize` request with `InvalidParams` and
  `{document, path, reason, profileVersions, contextVersions}` as data. The
  server never falls back to a broader profile.
- **Context.** `initializationOptions.defaultContext` is the context of every
  document until the client sends the `luascript/setDocumentContext`
  notification with `{uri, context}` for it, which replaces the whole context
  of that open document and republishes its diagnostics at the same text
  version. An identical push is ignored. An invalid push keeps the last valid
  context and is reported with a `window/showMessage` error. Closing a document
  drops its context.
- **Context refresh.** A context replacement can refresh colors and hints
  without changing the text version. A client can advertise
  `workspace.semanticTokens.refreshSupport` or `workspace.inlayHint.refreshSupport`
  at initialize. The server sends the corresponding parameterless
  `workspace/semanticTokens/refresh` or `workspace/inlayHint/refresh` request.
  These workspace requests ask the client to re-query its views. While a
  request awaits a reply, further replacements for that session are coalesced
  into one trailing request for that method. With refresh support disabled
  for a view, the client that pushes the context can invalidate that view for
  the affected URI and re-request `textDocument/semanticTokens/full` or
  `textDocument/inlayHint` after the push. Track a local context revision per
  URI and discard results from requests sent before the current context, even
  when their text version matches.
- **Text.** The server advertises full synchronization and UTF-16 positions. A
  change must carry the whole text and a newer version. A character past the end
  of a line means the end of that line.
- **Diagnostics** are pushed as complete, versioned replacements 30 ms after a
  change, from the newest text at that moment, and cleared on close. A burst of
  edits is diagnosed once. A pass that finishes
  after an edit, a context replacement, a close, or a reopen is discarded.
- **Coloring and navigation.** The server answers
  `textDocument/semanticTokens/full` with the published legend,
  `textDocument/documentSymbol` (nested, or flat for a client without
  `hierarchicalDocumentSymbolSupport`), `textDocument/definition`,
  `textDocument/references`, `textDocument/documentHighlight`, and
  `textDocument/rename`. Clients that announce
  `textDocument.rename.prepareSupport` receive
  `renameProvider: {prepareProvider: true}` and can call
  `textDocument/prepareRename` before prompting for a new name. Other clients
  receive `renameProvider: true`. Preparation returns `{range, placeholder}`
  on an eligible target and `null` elsewhere. Invalid request parameters fail
  with `InvalidParams`. A rejected rename fails with `RequestFailed` and the
  reason. A client that announces `workspace.workspaceEdit.documentChanges`
  gets the edit with the document version it was computed from. The
  `luascript/symbolReferences` request takes `{uri, set, name}` and returns the
  locations in that one open document, and
  `capabilities.experimental.luascript.symbolReferencesProvider` advertises it.
  `luascript/symbolAtPosition` takes `{textDocument: {uri}, position: {line, character}}`
  for an open document and returns `{set, name, range, declared}` or `null`.
  The range covers just the spelling of the label. The result reflects the
  current context, including replacements without a text version change.
  `capabilities.experimental.luascript.symbolAtPositionProvider` advertises it.
- **Call hierarchy.** `callHierarchyProvider` advertises
  `textDocument/prepareCallHierarchy` at a function's declaring name or at the
  name in a resolved call. Send the returned item, including its opaque
  `data`, to `callHierarchy/incomingCalls` or `callHierarchy/outgoingCalls`.
  Each response groups direct calls between named functions in that draft by
  caller or callee, with call expression ranges in source order. Items from
  either response can be expanded in turn. Aliases and method calls are
  included when analysis resolves the callee. Prepare returns `null` when
  there is no named target. A mismatched or stale item is rejected with
  `InvalidParams`. Prepare again after a change to the text or context or
  after reopening the document.
- **Generated API definitions.** Clients that announce LSP 3.18
  `workspace.textDocumentContent`, including an empty capability object,
  receive `capabilities.workspace.textDocumentContent.schemes` with
  `luascript-api`. Go to Definition follows resolved sandbox and static host
  declarations to a read-only Lua document for the active profile. The client
  fetches it with `workspace/textDocumentContent`, passing `{uri}` and
  receiving `{text}`. Treat the URI as opaque and use it as returned by
  the server. A definition in the open draft takes precedence.
  Oversized content yields no virtual location. A direct request for that
  content fails with `RequestFailed`, and an unrecognized URI fails with
  `InvalidParams`.
- **Structure and formatting.** The server answers
  `textDocument/foldingRange`, `textDocument/selectionRange`,
  `textDocument/inlayHint` (parameter names, never for the implicit receiver
  of a method call), `textDocument/formatting`, and
  `textDocument/rangeFormatting`. Clients that advertise
  `textDocument.rangeFormatting.rangesSupport` can use the LSP 3.18
  `textDocument/rangesFormatting` request to format multiple selections at
  once. After a line break, `textDocument/onTypeFormatting` indents the new
  line and inserts a missing `end` after `then`, `do`, and a function's
  parameter list. Formatting uses one fixed
  style that only changes spaces and tabs between tokens, and returns no edits
  for incomplete source. [docs/formatting.md](formatting.md) documents
  the style and every rule.
- **Inline completion.** A client that sends `textDocument.inlineCompletion: {}`
  at initialize gets `inlineCompletionProvider` and can request
  `textDocument/inlineCompletion`. An explicit request uses
  `context.triggerKind: 1` and can return several previews in completion order.
  An automatic request uses `context.triggerKind: 2` and returns a preview only
  when one candidate matches, before the count limit is applied. A request may
  include `context.selectedCompletionInfo: {range, text}` to extend the current
  selection. Ranges use UTF-16 positions. Malformed contexts and selection
  ranges fail with `InvalidParams`. Inline snippets use the inline capability
  independently of ordinary completion's snippet setting.
- **Requests** are answered from the text and context their document had when
  the request arrived. `$/cancelRequest` answers a waiting or running request
  with `RequestCancelled`. Each request gets exactly one response.

Every queue and result is bounded. The
defaults are `lsp.DefaultLimits()`, and a Go host changes them through
`lsp.Options.Limits`.

| Limit | Default | Beyond it |
|---|---|---|
| `MaxMessageBytes` | 4 MiB | The message is skipped and refused with `InvalidRequest` under a null id |
| `MaxNestingDepth` | 64 | The message is refused with `InvalidRequest` |
| `MaxURIBytes` | 4096 | The `didOpen` is rejected |
| `MaxOpenDocuments` | 256 | The `didOpen` is rejected |
| `MaxOpenBytes` | 8 MiB | The text is not retained and gets one `source-limit` diagnostic |
| `MaxSourceBytes` | 16 KiB, lowered by the profile | The text is not retained and gets one `source-limit` diagnostic. Queries answer `null`. |
| `MaxSyntaxDepth`, `Semantic` | The `pkg/analysis` defaults | An `analysis-limit` warning next to what was still proved |
| `MaxWorkers` | 4, plus one for diagnostics | Requests wait in the queue |
| `MaxQueuedRequests` | 64 | The request fails at once with `RequestFailed` |
| `MaxCompletionItems` | 1000 | Completion lists are cut and `isIncomplete` is set. Explicit inline results keep their first items. |
| `MaxDiagnostics` | 1000 | The set is cut and gains an `analysis-limit` warning |
| `MaxResultBytes` | 4 MiB | Completion lists and diagnostic sets are cut as above. Inline results keep the longest prefix that fits. An oversized first inline item or other result fails with `RequestFailed`. |

A rejected notification has no response, so the server reports it with a
`window/showMessage` error of at most 1024 bytes and leaves the document as it
was. Input that cannot be framed ends the session with exit status 1. So does
`exit` without `shutdown`. The end of input is a clean stop: the server first
answers every request and publishes every diagnostic pass it had accepted, so a
complete transcript piped into `luascript lsp` gets a complete reply.

## Contributors

A host binary adds its own rules by registering trusted Go contributors. Each
callback is optional and receives a `context.Context` and an immutable
`lsp.Document{URI, Version, View}`, whose `*analysis.SemanticView` leads to the
syntax snapshot, source map, inferred values, and validated context and profile.

```go
server, err := lsp.NewServer(lsp.Options{
    Profile: profile,
    Contributors: []lsp.Contributor{{
        Name:        "worldscript",
        Diagnostics: func(ctx context.Context, document lsp.Document) ([]analysis.Diagnostic, error) { ... },
        Completion:  func(ctx context.Context, request lsp.CompletionRequest) ([]analysis.CompletionItem, error) { ... },
        Hover:       func(ctx context.Context, request lsp.HoverRequest) (*analysis.Hover, error) { ... },
        CodeActions: func(ctx context.Context, request lsp.CodeActionRequest) ([]lsp.CodeAction, error) { ... },
    }},
})
```

- **Additive and ordered.** The server computes its own result first, then calls
  contributors in registration order. Diagnostics merge through
  `analysis.MergeDiagnostics`. Completion items, hover sections, and code
  actions follow the built-in ones in registration order. Every action edits
  the requested document only.
- **Validated.** Ranges must lie inside the document, and completion and hover
  ranges must touch the cursor. A diagnostic code must be `<name>.<code>` and
  its source the contributor's name. `Limits` bound the combined result. One
  invalid value rejects the whole result.
- **Isolated.** An error, a panic, or an invalid value fails only that request
  with `InternalError`, or that diagnostic pass, which publishes nothing and is
  reported with `window/showMessage`. The next request or pass runs normally.
- **Cooperative cancellation.** The context ends on `$/cancelRequest`, when a
  diagnosed document changes or closes, and when the session ends. Contributors
  are trusted to return promptly then, to be safe for concurrent calls, and to
  stay offline like the server.

[`examples/lspcontributor`](../examples/lspcontributor) is a complete host server
built from the public packages alone.

`pkg/lsp/lsptest` drives a server from a test: a `Client` over any pair of
streams, `Start` for an in-memory session, and `Transcript` with `ReadMessages`
for one-shot runs of a binary.

## Quick fixes

`textDocument/codeAction` answers with `quickfix` actions for the diagnostics
the client sends in `context.diagnostics`:

- `unknown-global`, `unknown-member`, and `unknown-symbol` with a suggestion:
  replace the mistaken name, and nothing else, with the suggestion. A
  diagnostic without a suggestion gets no action.
- For `argument-type`, `comparison-type` and `return-type`, a direct string
  literal with a unique correction gets a replacement including its quotes.
  This also applies to misspelled keys in a closed set.
- `missing-entry`: insert an empty definition of the entry, with the
  parameters the profile declares, directly before the statement that returns
  the module. This needs exactly one top-level `return <name>` of the module
  table. Several returns, a nested return, or a returned expression that is not
  a plain name get no action, and neither does an entry that is unavailable or
  that the module may already define.

A sent diagnostic is fixed only while the snapshot the request arrived at still
reports it with the same range, code, and data. A diagnostic held from an older
text version or another context is stale and gets no action, and the edit always
comes from the current snapshot, never from the data the client sent. Each
quick fix lists the diagnostic it resolves. Quick fixes and contributor edits
target the requested URI. When the client announces
`workspace.workspaceEdit.documentChanges`, the action carries a single
`edit.documentChanges` entry with the text version captured by the request.
This lets clients reject an edit after the text changes. Clients without
that capability receive `edit.changes`. A client that also announces
`workspace.workspaceEdit.snippetEditSupport` receives an LSP 3.18 snippet edit
for a missing-entry fix, which places the caret in the new hook body.
Completion snippet support is negotiated independently. Plain edits insert
the same Lua text. In Go,
`view.CodeActions(analysis.CodeActionOptions{URI, Span, Diagnostics, Only})`
returns the plain actions.

For edit previews, clients advertise `workspace.workspaceEdit.documentChanges`
and `workspace.workspaceEdit.changeAnnotationSupport` (an empty object is
sufficient). `textDocument.rename.honorsChangeAnnotations` enables one
annotation for all occurrences in a local rename.
`textDocument.codeAction.honorsChangeAnnotations` independently enables
annotations for built-in typo corrections and missing-hook insertions,
including snippet edits. Each annotated edit uses `annotationId` to refer
to the label and description in the workspace edit's `changeAnnotations`.
The editor controls how it displays the preview. LSP 3.18
`WorkspaceEditMetadata` belongs to server-initiated `workspace/applyEdit`
requests. LuaScript includes its edits in rename and code-action responses.

### Code action documentation

A Go host can register [LSP 3.18 code action documentation](https://microsoft.github.io/language-server-protocol/specifications/lsp/3.18/specification/#codeActionOptions)
with `lsp.Options.CodeActionDocumentation`. Each
entry pairs a unique action kind with an `lsp.Command` whose title is displayed
in the editor. The host's editor implements that command to show the help.
LuaScript advertises the entries in `codeActionProvider.documentation` when
the client announces `textDocument.codeAction.documentationSupport` during
initialization. Without entries or client support, the provider remains
`true`. Help commands appear only in the initialize result.

The [example host](../examples/lspcontributor/main.go) registers `quickfix` help
with the command `questscript.showHelp`. Its editor can display the supplied
text argument in a help panel. The text explains when LuaScript can replace
a typo or insert a missing hook and why both repairs need a diagnostic that
still matches the current document.
