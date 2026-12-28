// Package analysis is the editor-facing analysis surface of LuaScript: the
// contracts a host and an editor supply, and the read-only views built from
// them. Nothing here executes Lua, reads a file the caller did not hand over,
// or changes what the runtime provides.
//
// # Profiles
//
// A [Profile] declares a host's API: symbol sets, key sets, globals, object types
// with fields and methods, the entries a chunk may define, compile options and
// the builtins to hide from analysis. It is static for a server session. A Go
// host builds the value directly; the stock binary reads the same contract as
// JSON. Both paths converge on [ValidateProfile], which yields an immutable
// [ValidatedProfile]:
//
//	profile, err := analysis.LoadProfile(data)        // JSON
//	profile, err := analysis.ValidateProfile(declared) // Go value
//
// [DefaultProfile] is the profile used when a host supplies none: the live
// sandbox, default compile options and no host declarations.
//
// A host that already describes its API as a [luascript.HostSurface] can call
// [ProfileFromHostSurface] to convert the declarations version 1 represents
// exactly. Everything else is rejected with a path into the surface. The
// typed profile stays the authoritative interface: the conversion is opt-in,
// infers no policy, and its result is validated again after it is enriched.
//
// # Document contexts
//
// A [DocumentContext] is the per-document state an editor owns: the active
// condition values, symbol set members, typed keys and extra fields at a
// field path. A context only has meaning against a profile, so it is validated by
// [ValidatedProfile.ValidateContext] into an immutable [ValidatedContext].
//
// Globals, fields, methods, symbol sets and module entries accept [When]
// for a conjunction or [AnyOf] for alternative conjunctions. For a module
// hook with different signatures or policies under disjoint conditions,
// [Chunk.EntryVariants] lists the contracts. The document context selects
// at most one per name.
//
// # Fail-closed readers
//
// Profile and context each carry an integer schema_version, currently 1,
// independent of the LuaScript release. The readers reject, with a
// [ValidationError] naming a path and a reason: unsupported versions, unknown
// fields, duplicate keys, trailing content, invalid UTF-8, conflicting names,
// dangling type and set references, invalid field paths, unknown exclusions
// and input over [MaxProfileBytes], [MaxDocumentContextBytes] or
// [MaxNestingDepth]. A rejected input yields no value, so a caller cannot
// continue with a broader contract than the one it was given. Validation
// visits names in sorted order, so identical input always reports the same
// first defect.
//
// Parsing checks shape and validation checks meaning. Go declarations skip
// parsing and pass through the same validation, which is what keeps the two
// forms equivalent.
//
// [ProfileSchema] and [DocumentContextSchema] return the published JSON
// Schemas. They describe shape; rules that depend on other declarations or on
// the live sandbox are enforced by validation alone.
//
// # Sandbox catalog
//
// [LiveCatalog] enumerates the globals and library members of the sandbox from
// the same standard library bundle a VM runs with, and attaches the
// documentation that the LuaLS exports of the CLI render. A profile's
// sandbox.exclude list narrows that catalog for analysis only:
// [ValidatedProfile.Sandbox] omits the excluded entries, while [LiveCatalog]
// and the runtime are unchanged. Hosts enforce their own runtime restrictions.
// sandbox.modules adds require, for a host that sets a module loader.
//
// # Syntax snapshots
//
// [ParseSyntax] builds an immutable [SyntaxSnapshot] of one source text. It
// follows the compiler's grammar but keeps going where the compiler stops:
// absent syntax becomes a missing [Node], stray tokens an error node, and
// every departure is listed as a [Recovery]. A snapshot holds the tokens,
// the comments, the node tree and a [SourceMap] that converts between byte
// offsets, UTF-16 protocol positions and compiler positions. Operator and
// suffix chains nest as deep as they are long, so descend with [Node.Walk]
// or a loop rather than recursion. [Node.Incomplete] marks every subtree
// that contains missing or malformed syntax.
//
// # Semantic view
//
// [Analyze] combines a snapshot with a [ValidatedContext] into an immutable
// [SemanticView], the answer to what a script can reach at any position:
//
//	snapshot, err := analysis.ParseSyntax(source, analysis.SyntaxOptions{ReservedGlobal: profile.ReservedGlobal()})
//	view, err := analysis.Analyze(snapshot, context, analysis.SemanticOptions{})
//
// The view resolves every name to a [Binding], a host global, a sandbox
// builtin, an excluded builtin or nothing ([SemanticView.ReferenceOf]), and
// lists the bindings in scope at a cursor ([SemanticView.VisibleAt]). It
// gives every expression a [Value] ([SemanticView.ValueOf]), following
// field chains, local aliases, method results and multiple results through
// assignments and branches. It reports how each member access and call
// resolved ([SemanticView.MemberOf], [SemanticView.CallOf]), which table
// the chunk returns ([SemanticView.Module]), which functions are the
// profile's entries ([SemanticView.Entries]), and the type a position expects from an argument
// list, an equality or an entry's results ([SemanticView.ExpectedAt]).
//
// Entry parameters take their declared types by position, whatever the
// script names them. Parameters of other document functions take the types
// their callers pass, when every caller is known and they agree.
//
// The view never guesses. A value is unknown when the evidence is missing
// or ambiguous: a computed index, a union receiver, branches that disagree,
// a local a closure assigns, a function that reaches code the analysis
// cannot see. Unknown is never proof that code is safe or that a name does
// not exist. Statuses such as [MemberNotFound] and [EntryMissing] are
// reported only where every alternative is declared.
//
// The view also evaluates each entry's effect policy. From every available
// entry that is bound to a function and declares forbid_effects it follows
// the calls of document functions it resolved, through receiver aliases,
// function aliases, parameters and any number of helpers, and records which
// functions the entry reaches. [SemanticView.EffectRestrictions] lists the
// entries that govern a function with the call chain from each, and
// [SemanticView.ForbiddenEffectsAt] answers whether calling a [Member] at a
// cursor is forbidden, for which entries and which effect tags, which is
// what completion hides a member by. Each entry is evaluated on its own, so
// a helper shared with a permitted entry is restricted only on behalf of the
// entry that forbids the effect. A function no restricted entry provably
// reaches has no restriction, which is not proof that none applies.
//
// The work is bounded. Scopes and bindings cost time linear in the source.
// Inference repeats whole passes until its summaries settle, within
// [SemanticOptions.MaxPasses] passes and [SemanticOptions.MaxSteps] steps.
// Effect propagation visits a function once per entry, so recursion and
// cycles end, within [SemanticOptions.MaxEffectSteps] steps; what it proved
// before that budget ran out is kept.
// [SemanticView.Limits] names any budget that ran out, including the
// snapshot's depth limit, and the values that depended on the unfinished
// work are unknown. Recursion follows blocks and function bodies only,
// which [SyntaxOptions.MaxDepth] bounds.
//
// A view is a pure function of its snapshot, context and options. It holds
// no state shared with other views, so documents cannot affect each other,
// and a caller replaces a view by building a new one from the current text
// and context.
//
// # Diagnostics
//
// [Diagnose] is the whole diagnostic pass of one document: it applies the
// byte limit, parses, analyzes and returns a [Diagnosis] with the ordered
// findings and the snapshot and view behind them. A caller that already
// holds a view calls [SemanticView.Diagnostics].
//
//	diagnosis, err := analysis.Diagnose(source, context, analysis.DiagnoseOptions{})
//
// Compile errors come from the real compiler, run with the profile's compile
// options ([SyntaxSnapshot.CompileDiagnostics]); recoveries of the tolerant
// parser are never reported. The remaining findings check the document
// against the host contract: unknown globals, members and symbols, gated or
// excluded names, argument counts and types of host signatures, what entry
// functions return, the chunk shape and any required module entries. A
// call of a member tagged with an effect is a forbidden-effect for every
// entry that reaches it and forbids that tag, once per entry, call and tag,
// with the entry and the calls leading to it in [Diagnostic.Related]. Each
// [Diagnostic] carries a stable [DiagnosticCode], a UTF-16 [Range] over the
// offending token and a data value of the type its code documents, which is
// what a client builds a fix from.
//
// A finding is reported only where the view proved it. An unknown value, a
// missing node or an unfinished construct reports nothing, so one mistake
// does not cascade: "items.pelte" is one unknown-symbol, and the call it is
// passed to stays quiet. An unavailable name is reported as unavailable and
// never also as unknown. Source over the byte limit gets a single
// source-limit and nothing else, and an exhausted budget is reported as
// analysis-limit next to whatever was still proved.
//
// [MergeDiagnostics] defines the published order: by range, code, message
// and data. Every pass merges through it, so the order is the same whatever
// produced the findings.
//
// [RankNames] and [SuggestName] are the typo ranking behind every
// suggestion. [When.Failures], [AnyOf.Failures] and [ValidatedContext.FailedConditions]
// explain why a gate fails. Diagnostics, completion, hover and code actions
// share them.
//
// # Cursor queries
//
// A view answers what an editor asks at a cursor, given as a byte offset:
// [SemanticView.Completion], [SemanticView.Hover] and
// [SemanticView.SignatureHelp]. They know nothing about a transport. Each
// takes the capabilities a client negotiated as explicit options and returns
// a value whose JSON encoding is the protocol result, so a server and a
// command line that marshal the same value print the same bytes. A nil
// [Hover] or [SignatureHelp] encodes as null.
//
//	list, err := view.Completion(offset, analysis.CompletionOptions{SnippetSupport: true})
//	hover, err := view.Hover(offset, analysis.HoverOptions{ContentFormat: analysis.MarkupMarkdown})
//	help, err := view.SignatureHelp(offset, analysis.SignatureHelpOptions{})
//
// Completion lists the members a receiver offers in the access style
// written, dot members after "." and methods after ":", and elsewhere the
// symbols the position expects, the bindings in scope, the globals and the
// keywords, in that order. It leaves out whatever a script may not use
// there: a declaration whose gate fails, an excluded builtin, a shadowed
// global and a member whose call the effect policy forbids at the cursor.
// After "function module." it lists only [SemanticView.MissingEntries], each
// inserting the definition [EntryDefinitionSnippet] builds. Every item
// carries an explicit replacement range over the identifier at the cursor
// and a sort text that restates the list order.
//
// The queries conclude only what the view proved. An unknown receiver
// offers no members, an unresolved name has no hover and an unknown callee
// no signature. An offset outside the source or inside a UTF-8 sequence and
// an unsupported option are rejected with an error. A list that could not
// hold every candidate says so in [CompletionList.IsIncomplete].
//
// # Code actions
//
// [SemanticView.CodeActions] turns diagnostics into edits. It takes the
// diagnostics a client holds, a span and the document's URI as explicit
// [CodeActionOptions] and returns [CodeAction] values that encode as
// protocol code actions.
//
//	actions, err := view.CodeActions(analysis.CodeActionOptions{URI: uri, Span: span, Diagnostics: held})
//
// A typo diagnostic that carries a suggestion is fixed by replacing the
// mistaken name, and a missing-entry by inserting the definition
// [EntryFunctionSnippet] builds before the statement that returns the
// module. A held diagnostic only selects one the view reports now, and the
// edit is built from that: a diagnostic of older text, a typo without a
// suggestion, an entry that is unavailable or may already be defined, and a
// module without exactly one top-level return of a plain name get no
// action.
// # Coloring, outlines and navigation
//
// The same view colors a document, outlines it and follows its names, under
// the same convention: a method that takes a byte offset where it needs a
// cursor and returns a value whose JSON encoding is the protocol result. A
// result that names the document takes the URI to name it by, which is
// copied into the result and never read.
//
//	tokens := view.SemanticTokens()
//	outline := view.DocumentSymbols()
//	location, err := view.Definition(offset, uri)
//	references, err := view.References(offset, analysis.ReferenceOptions{URI: uri})
//	highlights, err := view.DocumentHighlights(offset)
//	edit, err := view.Rename(offset, analysis.RenameOptions{URI: uri, NewName: "total"})
//	uses, err := view.SymbolReferences(uri, "items", "pelt")
//	symbol, err := view.SymbolAtPosition(offset)
//
// [SemanticView.SemanticTokens] encodes [SemanticView.ClassifyTokens]
// against [SemanticTokenLegend], whose entries never move: the standard
// types comment, keyword, string, number, operator, variable, parameter,
// function, method, property and namespace, then entryFunction, hostMember,
// symbolSet, symbol and unknownSymbol, with the modifiers declaration,
// readonly and defaultLibrary. Lengths and columns count UTF-16 code units
// and a token that spans lines is sent once per line.
// [SemanticView.DocumentSymbols] lists every function defined under a name,
// nested as the source nests them, and marks the ones bound to profile
// entries. Both work from whatever the tolerant parser recovered.
//
// [SemanticView.Definition], [SemanticView.References],
// [SemanticView.DocumentHighlights] and [SemanticView.Rename] follow one
// local or upvalue: the declaration and the name expressions bound to it.
// Definition also follows a unique definition of a document table field or
// method, including through stable aliases and plain quoted keys. Its range
// covers the name alone, and unproven definitions return nil. References
// and highlights also follow a symbol read from a symbol set when the
// cursor touches its identifier or the name in a plain quoted key.
// [SemanticView.SymbolReferences] finds it by set and name without a
// cursor. A symbol is identified by the set its receiver is
// declared as and the name as written, so the same label in another set is
// a different symbol, and a label the context no longer declares is still
// found. Its declaration belongs to the client, so it has no definition
// here and cannot be renamed. [SemanticView.SymbolAtPosition] returns its
// identity, spelling range and declaration status at the cursor, or nil
// when the cursor identifies no symbol.
//
// A rename is an edit, so it fails closed with [ErrRenameRejected]: for
// anything but a local, for a new name that is not one identifier, and
// whenever the renamed text would bind any name differently, which is
// checked by resolving the renamed text again rather than by rule. Past the
// syntax depth limit names are not reliably resolved: a rename is refused
// there, and the read-only queries answer from what was resolved, next to
// the analysis-limit diagnostic the document carries.
//
// # Structure and formatting
//
// [SyntaxSnapshot.FoldingRanges] and [SyntaxSnapshot.SelectionRanges] read
// the shape of the syntax tree, and [SemanticView.InlayHints] names the
// parameter each call argument binds, leaving out the implicit receiver of
// a method call. [SemanticView.InlayHintsWithOptions] can also hint the
// inferred host object types of stable locals at their declarations.
//
// [SyntaxSnapshot.Format] and [SyntaxSnapshot.FormatRange] lay the document
// out in one fixed style, whose only option is the indentation unit of
// [FormatOptions]. They change spaces and tabs between tokens and nothing
// else: every token, comment, string and line break is kept, so the result
// compiles to the same code. [SyntaxSnapshot.FormatOnType] indents the line
// a typed line break starts and inserts the "end" a block opened on the
// line above still lacks.
//
// These are edits, so they fail closed. Source that is not Complete is
// formatted with no edits; an "end" is inserted only when parsing the
// edited text again shows it closed exactly one block; every edit list is
// applied and scanned again before it is returned, and withheld unless the
// tokens and comments are the ones the document had; and text that would
// grow over the source limit fails with a [SourceTooLargeError] instead of
// a partial result.
package analysis
