// Package lsp serves the LuaScript analysis over the Language Server
// Protocol 3.17, with selected features negotiated from 3.18. A [Server]
// is configured once, for one host profile, and
// every [Server.Serve] call runs an independent session over two streams:
//
//	server, err := lsp.NewServer(lsp.Options{Profile: profile, Version: version, Commit: commit})
//	err = server.Serve(ctx, os.Stdin, os.Stdout)
//
// The stock binary runs this as "luascript lsp" and a host binary runs it
// with its own profile. Both answer with the values of package analysis,
// encoded as they are: a response is byte for byte the JSON encoding of
// what the matching SemanticView query returns for the same text, context
// and negotiated options, and each published diagnostic is the encoding of
// an analysis.Diagnostic. With LSP 3.18 content support, a definition can
// also point to the generated API document described below.
// Hosts can extend completion, hover, code actions and diagnostics by
// registering contributors.
//
// # Offline by construction
//
// A session reads its input stream and writes its output stream. It opens
// no file, starts no process, makes no connection and runs no Lua. A URI is
// an opaque name. Client draft URIs are compared for equality and echoed
// back. The client owns their text. The luascript-api scheme is reserved
// for the generated API document. The output stream carries protocol
// messages only. Diagnostics about the session go to [Options.Log].
//
// # Lifecycle
//
// The session follows the protocol: initialize, then requests and
// notifications, then shutdown and exit. A request before initialize is
// answered with [CodeServerNotInitialized] and a notification is dropped.
//
// The initialize result reports serverInfo.name and serverInfo.version, and
// in capabilities.experimental.luascript an [ExperimentalCapabilities]: the
// build's commit and the profile and context schema versions the server
// reads. It advertises UTF-16 positions, full text synchronization,
// completion, hover, signature help, code actions, full-document semantic
// tokens with the legend of analysis.SemanticTokenLegend, document symbols,
// definition, references, document highlight and rename, and in the
// experimental object symbolReferencesProvider for [MethodSymbolReferences]
// and symbolAtPositionProvider for [MethodSymbolAtPosition].
//
// A client that announces textDocument.inlineCompletion receives the
// inlineCompletionProvider capability. An explicit inline completion can
// return multiple previews. An automatic request returns at most one, and
// only when the prefix has a single match.
//
// A profile is fixed for the server. When the host could not obtain one it
// passes [Options.ProfileError] instead, and initialize fails with
// [CodeInvalidParams] and a [ContractErrorData] naming the path and reason
// and the supported versions. The same happens for an invalid
// initializationOptions.defaultContext. A session that failed to initialize
// stays uninitialized and never falls back to a broader profile.
//
// A session ends when the client sends exit, when the input ends, when the
// input can no longer be framed, when a write fails and when the context
// ends. In the first three cases it first finishes the work it had
// accepted, so a complete transcript piped through a session gets a
// complete reply.
//
// # Documents and contexts
//
// The client owns the text. didOpen, didChange and didClose are handled in
// the order received. A change must carry the whole text and a version
// newer than the one held, or it is rejected. Each open document has a
// document context. On each open, an exact URI match in the host's
// [Options.DocumentContexts] takes precedence over the client's
// initializationOptions.defaultContext. Without either, the context is
// empty. The notification [MethodSetDocumentContext] with
// params {uri, context} replaces the whole context of one open document. A
// push identical to the context in effect is ignored. Closing a document
// drops its context.
//
// A replacement requests a workspace refresh of semantic tokens and inlay
// hints for each advertised refreshSupport capability. Each method has at
// most one request awaiting a reply, with one trailing request if further
// replacements occurred. For either method without refresh support, a client
// that pushes context can invalidate its cached view for that URI and re-query
// after the push. Discard replies to queries issued under an older context
// revision, even if the text version is still current.
//
// A notification has no response, so one the server does not apply is
// reported through a window/showMessage error of bounded length, and
// logged. That covers a stale version, a ranged or empty change, an invalid context,
// a push or a change for a document that is not open, and an open beyond
// [Limits.MaxOpenDocuments]. The state the document had before stays in
// effect, and no other document is touched.
//
// # Generated API definitions
//
// A client that announces workspace.textDocumentContent receives
// workspace.textDocumentContent.schemes listing luascript-api. The
// workspace/textDocumentContent request takes {uri} and returns {text} for
// the generated Lua declarations of the server's sandbox and host profile.
// The range of a virtual definition selects its name in that text. Definitions
// in the draft take precedence. Draft text synchronization ignores URIs in
// this scheme, and content requests require the active profile's generated
// URI. A virtual location is omitted if the URI or complete JSON content
// exceeds the configured limits. Requesting oversize content directly
// fails with [CodeRequestFailed] and [LimitResultBytes].
//
// # Snapshots, diagnostics and stale work
//
// Every accepted change of text or context gives a document a new immutable
// snapshot, identified by URI, open generation, text version and context
// revision. A snapshot is analyzed at most once, and its queries and its
// diagnostic pass share that analysis.
//
// Diagnostics are pushed as complete, versioned replacements. A pass runs
// [Limits.DiagnosticDelay] after the first change it covers and takes the
// newest snapshot at that moment, so a burst of edits is diagnosed once and
// a document that never stops changing is still diagnosed. A pass is published
// only while its snapshot is still the document's current one, so a pass
// that finishes after an edit, a context replacement, a close or a reopen
// is discarded, and publications for a document never go back in time.
// Closing a document publishes an empty set for it. Related locations are
// added as relatedInformation for a client that announced support, and
// left out otherwise.
//
// A request is answered from the snapshot its document had when the request
// arrived, whenever a worker gets to it, so the payload of a response does
// not depend on scheduling.
//
// # Bounds
//
// Input handling never waits for analysis. One goroutine reads and applies
// messages; [Limits.MaxWorkers] workers answer requests and one more
// computes diagnostics. Every queue and result is bounded by [Limits]:
//
//	Limit               Default   Beyond it
//	MaxMessageBytes     4 MiB     the message is skipped and refused under a null id
//	MaxNestingDepth     64        the message is refused
//	MaxURIBytes         4096      the didOpen is rejected
//	MaxOpenDocuments    256       the didOpen is rejected
//	MaxOpenBytes        8 MiB     the text is not retained: source-limit
//	MaxSourceBytes      16 KiB    the text is not retained: source-limit
//	MaxSyntaxDepth      400       analysis-limit warning
//	Semantic            analysis  analysis-limit warning
//	MaxWorkers          4         requests wait in the queue
//	MaxQueuedRequests   64        the request fails with CodeRequestFailed
//	MaxCompletionItems  1000      the lists are cut, with isIncomplete for ordinary completion
//	MaxDiagnostics      1000      the set is cut with an analysis-limit warning
//	MaxResultBytes      4 MiB     inline lists keep a fitting prefix, other results as below
//
// Completion lists and diagnostic sets are shortened to fit MaxResultBytes.
// A single oversized inline item at the start of a list and any other
// oversized result fail with [CodeRequestFailed].
//
// A format request whose edits would grow the text over MaxSourceBytes
// fails with [CodeRequestFailed] and [LimitSourceBytes], and returns none
// of them.
//
// A frame header is at most 8 lines of 256 bytes, a window/showMessage text
// at most 1024 bytes, and at most 64 messages wait to be written, after
// which the session slows down to the pace of its reader. Text is never
// truncated: a document over the active source limit keeps no text, gets
// exactly one source-limit diagnostic and answers null to queries until a
// change brings it back under the limit.
//
// # Cancellation and failures
//
// $/cancelRequest answers a request that is still waiting or running with
// [CodeRequestCancelled], at once, and gives a waiting request's place in
// the queue back. Every request gets exactly one response. A panic in a
// request handler fails that request with [CodeInternalError], and a panic
// in a diagnostic pass publishes nothing for that pass; the session goes
// on. A message that is not valid JSON-RPC is answered as the specification
// defines, and input that cannot be framed ends the session with an error
// wrapping [ErrMalformedFrame].
//
// # Code actions
//
// textDocument/codeAction answers with the quick fixes of
// analysis.SemanticView.CodeActions for the diagnostics the client sends
// in context.diagnostics: a suggested name for an unknown-global,
// unknown-member or unknown-symbol, a literal correction for an argument,
// comparison or result, and a definition for a missing-entry.
// The request is answered from the snapshot it arrived at, and a diagnostic
// is fixed only while that snapshot still reports it with the same range,
// code and data, so one held from an older text version or another context
// is stale and gets no action. The replacement and the insertion come from
// the snapshot, never from the data the client sent. Each action carries
// kind "quickfix", the diagnostic it resolves and an edit whose "changes"
// name the requested document alone.
//
// # Contributors
//
// A host adds its own analysis by registering a [Contributor] in
// [Options.Contributors]: callbacks for diagnostics, completion, hover and
// code actions, each optional. A callback receives a context and the
// immutable [Document] it is asked about, whose View gives the public
// syntax, type, range and context views of package analysis.
//
// Contributions are additive. The server computes its own result first and
// then calls the contributors in registration order. Their diagnostics
// merge with the built-in ones in the one order analysis.MergeDiagnostics
// defines; their completion items, hover text and code actions follow the
// built-in ones in registration order. A server without contributors
// answers exactly as described above.
//
// What a contributor returns is validated before any of it is sent: ranges
// must lie inside the document, a diagnostic code must be "<name>.<code>"
// under the contributor's name, and the combined result is subject to
// [Limits] like a built-in one. An invalid value, an error and a panic fail
// only the work at hand: the request is answered with [CodeInternalError],
// or the diagnostic pass publishes nothing and is reported with a
// window/showMessage error, so no partial result is ever shown. Text over
// the active source limit is not analyzed, and no contributor is asked
// about it.
//
// Contributors run in the server's process and are trusted. Cancellation is
// cooperative: the context of a request ends when the client cancels it,
// the context of a diagnostic pass ends when its document changes or
// closes, and both end with the session. A callback is expected to return
// promptly then, because the server cannot interrupt it and its worker
// stays occupied until it does. Contributors are bound by the offline rules
// above. [Contributor] states the contract in full.
//
// # Protocol notes
//
// A position is a zero-based line and a count of UTF-16 code units. A
// character past the end of its line means the end of the line, as the
// protocol defines; a line that does not exist and a character inside a
// surrogate pair are rejected with [CodeInvalidParams].
//
// Signature help reports the parameter count as activeParameter when the
// cursor is past the declared parameters, which is what the analysis
// returns. LSP 3.17 cannot express "no active parameter", so a client that
// follows its default would highlight the first one. A client that
// announces signatureInformation.noActiveParameterSupport, defined by the
// next protocol version, gets a null activeParameter instead.
//
// A document's outline is sent as nested DocumentSymbol values to a client
// that announces documentSymbol.hierarchicalDocumentSymbolSupport, and
// otherwise as the flat SymbolInformation list of the same functions, each
// located by the URI of the request.
//
// Definition, references, highlight and rename follow locals and upvalues
// of the one document. Definition also follows unique definitions of
// document table fields and methods.
//
// A client that announces
// textDocument.rename.prepareSupport gets renameProvider with prepareProvider
// set to true. Other clients get the boolean renameProvider. The
// textDocument/prepareRename request returns a {range, placeholder} pair for
// an eligible target and null for an ineligible target. Bad params fail with
// [CodeInvalidParams]. The rename request checks the current snapshot again.
//
// A rename the analysis rejects, such as one of a host
// member, to an invalid name or one that would capture another name, fails
// with [CodeRequestFailed] and the reason, and leaves nothing changed. Its
// edit is a WorkspaceEdit with changes keyed by the request's URI. A client
// that announces workspace.workspaceEdit.documentChanges gets
// documentChanges instead, which name the document version the edit was
// computed from, so the client can refuse an edit that an intervening
// change has made stale. With workspace.workspaceEdit.changeAnnotationSupport,
// textDocument.rename.honorsChangeAnnotations enables a preview annotation
// shared by all occurrences. textDocument.codeAction.honorsChangeAnnotations
// independently enables previews for built-in versioned quick fixes.
//
// textDocument/foldingRange, textDocument/selectionRange and
// textDocument/inlayHint answer with the values of
// analysis.SyntaxSnapshot.FoldingRanges and SelectionRanges and of
// analysis.SemanticView.InlayHintsWithOptions. By default inlay hints name
// call parameters, leaving out the implicit receiver of a method call.
// Clients that set initializationOptions.inlayTypeHints to true also see
// inferred host object types after eligible local names. More positions than
// analysis.MaxSelectionRangePositions are rejected with
// [CodeInvalidParams], and a position whose ranges nest deeper than
// analysis.MaxSelectionRangeDepth fails the request with
// [CodeRequestFailed] and [LimitSelectionRangeDepth] instead of being
// answered with a shortened chain.
//
// textDocument/formatting and textDocument/rangeFormatting answer with the
// edits of analysis.SyntaxSnapshot.Format and FormatRange, which define the
// one style. The request must state options.tabSize and
// options.insertSpaces, the only options the style reads; any other member
// of the options is ignored, and options the style cannot honor are
// rejected with [CodeInvalidParams]. Incomplete source and text that is
// already formatted get an empty array. textDocument/onTypeFormatting is
// advertised for "\n" alone and answers with the edits of FormatOnType:
// the indentation of the new line and, where a block opened on the line
// above has none, its "end".
//
// [MethodSymbolReferences] takes {uri, set, name} and returns a Location
// array in source order for that one open document: every place it reads
// name from the symbol set, whether or not the context declares the name.
// A set the profile does not declare, an empty name and a document that is
// not open are rejected with [CodeInvalidParams].
//
// [MethodSymbolAtPosition] takes a textDocument and a UTF-16 position in
// that open document, and returns {set, name, range, declared} or null. The
// range covers the spelling without quotes. Declared reflects the active
// profile and document context at the time of the request. Positions and
// invalid params follow the other text document position requests.
//
// Package lsptest drives a server from a test.
package lsp
