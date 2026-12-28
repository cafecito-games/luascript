# Host profiles and document contexts

[← README](../README.md)

- [Conditional declarations and module entries](#conditional-declarations-and-module-entries)
- [Enabling `require`](#enabling-require)
- [Describing a returned function](#describing-a-returned-function)
- [Checking document keys and values](#checking-document-keys-and-values)
- [Converting an existing `HostSurface`](#converting-an-existing-hostsurface)
- [Semantic view](#semantic-view)
- [Diagnostics](#diagnostics)
- [Completion, hover, and signature help](#completion-hover-and-signature-help)
- [Semantic tokens, outlines, and navigation](#semantic-tokens-outlines-and-navigation)

`pkg/analysis` holds the contracts that editor tooling analyzes a script
against. It never executes Lua and never changes what the runtime provides.
The contract is specified in
[docs/design/language-server.md](design/language-server.md).

A **profile** declares a host's API: symbol sets, globals, named object types
with fields and methods, the entries a chunk may define, compile options, and
the builtins to hide from analysis. A **document context** is the per-document
state an editor owns: active condition values, each symbol set's members, and
extra fields at a field path. A Go host declares both as values. The stock
binary reads the same contracts as JSON.

```go
profile, err := analysis.LoadProfile(profileJSON) // or analysis.ValidateProfile(declared)
if err != nil {
	// *analysis.ValidationError, for example:
	// profile: $.types.Player.fields.bag.type: dangling type reference "Bag"
}
context, err := profile.LoadContext(contextJSON)

profile.Sandbox().Globals() // the live sandbox adjusted by the profile's sandbox section
context.SetMembers("items") // profile constants, then the document's symbols
```

Both carry an integer `schema_version`, currently `1`. The readers fail
closed: unsupported versions, unknown fields, duplicate keys, trailing
content, conflicting names, dangling type or set references, invalid field
paths, unknown sandbox exclusions, and oversized or over-nested input are each
rejected with a path and a reason, and a rejected input yields no value.

`sandbox.exclude` narrows analysis only. A profile that excludes `coroutine`
and `math.random` hides them from `profile.Sandbox()`, while
`analysis.LiveCatalog()`, `luascript describe --json`, and the runtime still
provide them. Hosts enforce their own runtime restrictions. `sandbox.modules`
adds [`require`](#enabling-require) in the same way, for analysis only.

The JSON Schemas live in [pkg/analysis/schemas](../pkg/analysis/schemas) and are
printed by `luascript describe --profile-schema` and `--context-schema`. They
describe shape; rules that depend on other declarations or on the live sandbox
are enforced by the Go validator alone. A standalone example profile and
context are in [pkg/analysis/examples](../pkg/analysis/examples).

## Conditional declarations and module entries

A global, field, method, symbol set or module entry can use `when` to require
all the listed conditions. Use `any_of` instead when any one of several
condition maps grants access. For example, this global is available to object
and chest scripts from level 3 and shared scripts from level 5.

```json
{
  "schema_version": 1,
  "symbol_sets": {"poses": {}},
  "globals": {
    "poses": {
      "type": {"set": "poses"},
      "any_of": [
        {"kind": {"in": ["object", "chest"]}, "level": {"min": 3}},
        {"kind": {"in": ["shared"]}, "level": {"min": 5}}
      ]
    }
  }
}
```

In Go, set the declaration's `AnyOf` field to an `analysis.AnyOf` slice of
`analysis.When` maps. The slice and its maps must be nonempty. A missing
condition or a value of the wrong kind fails that predicate. A declaration
without either gate is always available.

When a module hook's contract varies by document, list its alternatives under
`chunk.entry_variants` (`Chunk.EntryVariants` in Go). The
[example profile](../pkg/analysis/testdata/profile/valid/entry-variants.json)
gives `on_used` two parameters for object and shared scripts, one for item
scripts, and forbids player mutations only for shared scripts. Each variant
has its own gate, parameters, results, `required` flag and `forbid_effects`.
A name can appear in either `entries` or `entry_variants`. The validator
rejects overlapping variants and limits each name in `entry_variants` to
64 condition maps across all its variants. If none matches, the editor
omits the hook from completions and reports a definition as unavailable
without assuming a signature or policy.

## Enabling `require`

The runtime provides `require` only when a host sets `VMOptions.ModuleLoader`,
so analysis reports it as an `unknown-global` by default. If your host sets a
loader, say so in the profile:

```json
{
  "schema_version": 1,
  "sandbox": {"modules": true}
}
```

In Go, set `ProfileSandbox.Modules`. Completion, hover, signature help and
generated API definitions then describe `require`, and calls are checked for a
string argument. The module it returns is `dynamic`, so its members are not
checked. The setting does not enable `require` at run time.

`sandbox.modules` needs luascript v0.11.0 or later. Older versions reject the
profile with an unknown field error. `schema_version` stays `1`.

If the profile must also load in older versions, or your host's `require` has a
different signature, leave `modules` off and declare the global yourself:

```json
{
  "schema_version": 1,
  "globals": {
    "require": {"type": {"function": {
      "params": [{"name": "name", "type": "string"}],
      "returns": [{"dynamic": true}]
    }}}
  }
}
```

A profile that sets `modules` cannot also declare a `require` global or exclude
`require`. Validation rejects both.

## Describing a returned function

For a script called through `VM.Call` or `VM.Call1`, set `chunk.returns` to
`"function"` and describe the single `chunk.entry`. The
[example profile](../pkg/analysis/examples/function-profile.json) declares
`Context.tick`, an empty `Args` type and a string result. The
[document context](../pkg/analysis/examples/function-context.json) adds
`Args.threshold` for this script. The [Go example](../pkg/analysis/example_function_test.go)
builds both declarations in memory.

Run the example from the repository root. An empty array means the script
passed analysis.

```sh
go run ./cmd/luascript diagnose \
  --profile pkg/analysis/examples/function-profile.json \
  --context pkg/analysis/examples/function-context.json \
  pkg/analysis/examples/function.lua
```

The [script](../pkg/analysis/examples/function.lua) returns a local function
named `act`. Returning a function literal works too. Both receive the declared
types by position, so authors can choose parameter names and omit unused
trailing parameters. The entry can specify `forbid_effects`, including effects
reached through helpers. For a returned table use `"module"` and named
`entries`. Omit `chunk` to impose no entry contract.

## Checking document keys and values

A profile can describe calls such as `world.state.get("steps")` even when each
document has different keys. The [example profile](../pkg/headless/parity/fixtures/v1/typed-state/profile.json)
declares a closed key set called `private`. Both `get` and `set` take a
parameter named `key` with type `{"key":"private"}`. The [document context](../pkg/headless/parity/fixtures/v1/typed-state/context.json)
supplies the concrete types.

```json
{
  "schema_version": 1,
  "keys": {"private": {"steps": "integer"}},
  "fields": {"Args": {"threshold": {"type": "integer"}}}
}
```

The result of `get` has type `{"optional":{"value_of":"key"}}`, so a read of
`"steps"` yields an integer or `nil`. The second argument of `set` has type
`{"value_of":"key"}` and requires an integer for that key. Wrap the write
type in `optional` if `nil` clears a value. A computed key whose value is
unknown cannot select a particular declared type.

The [Lua source](../pkg/headless/parity/fixtures/v1/typed-state/source.lua)
returns a function directly. It reads a list of records, checks the first
element, updates the counter and returns one of three status strings.
From the repository root, run both examples against the same profile and
context.

```sh
fixtures=pkg/headless/parity/fixtures/v1
for example in typed-state typed-state-errors; do
  go run ./cmd/luascript diagnose --json \
    --profile "$fixtures/typed-state/profile.json" \
    --context "$fixtures/typed-state/context.json" \
    "$fixtures/$example/source.lua"
done
```

The first result is `[]`. The second reports a misspelled key, a string
written to an integer key, two misspelled fields and an invalid status.

## Converting an existing `HostSurface`

A typed profile authored directly is the authoritative interface, and what a
new integration should write. A Go host that already describes its API as a
`luascript.HostSurface` for `RenderDefinitions` can opt in to
`analysis.ProfileFromHostSurface` to avoid declaring the compatible part twice:

```go
profile, err := analysis.ProfileFromHostSurface(surface)
if err != nil {
	// *analysis.ValidationError, for example:
	// host surface: $.handles[1].methods[0].returns[0].type: type "list<integer>": host surface lists are unsupported by conversion; declare the list in the profile
}
// Add symbol sets, conditions, effects, and the entry contract, then:
validated, err := analysis.ValidateProfile(profile)
```

The conversion covers typed global fields and functions and named handles
with fields, colon methods, and dot functions. It never widens a type, drops a
declaration, or infers policy; anything outside the subset is rejected with a
path into the surface. [docs/host-surface-conversion.md](host-surface-conversion.md)
has the mapping table, the rejected forms, and when to author a profile
directly instead. `HostSurface`, `RenderDefinitions`, and the CLI are unchanged.

## Semantic view

`analysis.ParseSyntax` builds a tolerant syntax snapshot that keeps the scopes
around unfinished code, and `analysis.Analyze` resolves it against a validated
context into an immutable, read-only `SemanticView`.

```go
snapshot, err := analysis.ParseSyntax(source, analysis.SyntaxOptions{ReservedGlobal: profile.ReservedGlobal()})
view, err := analysis.Analyze(snapshot, context, analysis.SemanticOptions{})

view.VisibleAt(offset)   // locals and upvalues in scope, nearest first
view.ValueOf(expression) // Bag for "ctx.player.bag", through aliases and method results
view.CallOf(call)        // the method invoked, its signature and its results
view.ExpectedAt(offset)  // an items symbol after "bag:take(", pages after "return "
view.Module()            // the returned table and the entries bound on it
view.Entries()           // module bindings or one directly returned entry named "return"
```

Entry parameters take their declared types by position, whatever the script
names them. Evidence that is missing or ambiguous leaves a value unknown,
never guessed: computed indices, union receivers, branches that disagree, and
locals a closure assigns. Inference is bounded by `SemanticOptions`, and
`view.Limits()` names any budget that ran out.

## Diagnostics

`analysis.Diagnose` runs the whole diagnostic pass of one document and returns
the ordered findings together with the snapshot and view behind them.

```go
diagnosis, err := analysis.Diagnose(source, context, analysis.DiagnoseOptions{})
for _, diagnostic := range diagnosis.Diagnostics {
	// diagnostic.Range is zero-based lines and UTF-16 code units.
	// json.Marshal(diagnostic) is an LSP diagnostic.
}
```

Compile errors come from the real compiler under the profile's compile options.
The other findings check the script against the host contract. Every diagnostic
has source `luascript`, a stable code, and a data object for tooling:

| Code | Reported for | Data |
| --- | --- | --- |
| `compile-error` | the compiler's first error | `line`, `column` when the compiler gave them |
| `source-limit` | source over the byte limit, as the only diagnostic | `limit`, `actual` |
| `unknown-global` | a name that is no local, host global, or builtin | `name`, `suggestion` |
| `unknown-member` | a name a known receiver does not declare | `name`, `receiver`, `suggestion` |
| `unknown-symbol` | a name that is no member of a symbol set | `set`, `name`, `suggestion` |
| `unavailable` | a declaration whose gate fails, or an excluded builtin | `name`, then `failed` or `excluded` and `exclusion` |
| `argument-count`, `argument-type` | a call that does not fit a host signature | `expected`, `actual`, `callee`, `argument`, `parameter`, and optional `suggestion` |
| `comparison-type` | a known string outside the declared choices in an equality comparison | `expected`, `actual`, `suggestion` |
| `return-type` | an entry function that returns the wrong values or ends without returning | `entry`, `expected`, `actual`, `index`, and optional `suggestion` |
| `chunk-shape` | a chunk that violates its declared return shape, or a non-function module entry | `expected`, `actual`, `entry` |
| `missing-entry` | a required, available entry the module lacks | `entry` |
| `analysis-limit` | an exhausted analysis budget | `limit`, `maximum` |

Only proven findings are reported. An unknown value or unfinished syntax
reports nothing, so `items.pelte` is one `unknown-symbol` suggesting `pelt` and
the call it is passed to stays quiet. `analysis.MergeDiagnostics` defines the
published order: by range, code, message, and data. `analysis.RankNames` is the
typo ranking behind every suggestion. `When.Failures` and `AnyOf.Failures`
explain failed gates. For alternatives, `failed` groups conditions by the
one-based `alternative` index in declaration order, then by condition name.
For unmatched variants the index counts condition maps across all variants.

## Completion, hover, and signature help

A semantic view answers the three cursor queries. Each takes a zero-based UTF-8
byte offset and the options a client negotiated, and returns a value whose JSON
encoding is the LSP result. `view.Syntax().SourceMap().PositionToOffset`
converts a protocol position.

```go
list, err := view.Completion(offset, analysis.CompletionOptions{
	SnippetSupport:      true,
	DocumentationFormat: analysis.MarkupMarkdown,
})
hover, err := view.Hover(offset, analysis.HoverOptions{ContentFormat: analysis.MarkupMarkdown})
help, err := view.SignatureHelp(offset, analysis.SignatureHelpOptions{LabelOffsetSupport: true})
```

- **Completion** lists dot members after `.` and methods after `:`. Elsewhere it
  ranks expected quoted strings, document keys and symbols such as
  `items.pelt` inside `bag:take(` ahead of local bindings, host globals,
  sandbox globals and keywords. Inside a quoted string, only relevant
  string choices appear. An edit replaces the identifier or quoted string
  under the cursor. In an unfinished string it stops at the cursor.
  A declaration is left out when its gate fails, the profile excludes it,
  a local shadows it, or calling it there would be a `forbidden-effect`.
  After `function npc.` it lists only the available
  entries the module does not define yet, as a snippet with the name,
  parameters, a body tab stop, and `end`, or as the same plain text without
  `SnippetSupport`. `isIncomplete` is set when `MaxItems` cut the list or an
  analysis budget ran out.
- **Inline completion** previews continuations with
  `view.InlineCompletion(offset, analysis.InlineCompletionOptions{TriggerKind: analysis.InlineCompletionInvoked})`.
  It uses the same eligible candidates and can insert a missing hook body, a
  host call with editable argument placeholders, or a symbol of the expected
  set. The replacement is on one line and covers the identifier at the cursor.
  The inserted text extends the identifier, including any suffix already typed,
  and keeps any existing call arguments. A selected completion supplies a byte
  range and text. The preview must use that same range and extend that text.
- **Hover** returns Markdown or plain text with the typed signature, summary,
  documentation, document detail, and failed conditions of the name under the
  cursor, plus the range of that identifier. On a string it can show the
  expected choices or the document key's type. It is `nil`, which encodes as
  `null`, when the name is unresolved.
- **Signature help** selects the innermost call and the zero-based active
  parameter. A colon call lists no `self`, a method called with a dot lists it
  first, and commas in strings, comments, and nested expressions do not count.
  It is `nil` outside a call the analysis can name.

`analysis.EntryDefinitionSnippet` and `analysis.EntryFunctionSnippet` build the
entry text on their own, and `view.MissingEntries()` lists the entries a script
can still define.

## Semantic tokens, outlines, and navigation

The same view colors a document, outlines it, and follows its names. A result
that names the document takes the URI to name it by, which is copied into the
result and never read.

```go
tokens := view.SemanticTokens()
outline := view.DocumentSymbols()
location, err := view.Definition(offset, uri)
references, err := view.References(offset, analysis.ReferenceOptions{URI: uri, IncludeDeclaration: true})
highlights, err := view.DocumentHighlights(offset)
target, err := view.PrepareRename(offset)
edit, err := view.Rename(offset, analysis.RenameOptions{URI: uri, NewName: "total"})
uses, err := view.SymbolReferences(uri, "items", "pelt")
symbol, err := view.SymbolAtPosition(offset)
```

- **Semantic tokens** use the legend `analysis.SemanticTokenLegend()` returns.
  Its entries keep their index, and later versions only append. The token types
  are the standard `comment`, `keyword`, `string`, `number`, `operator`,
  `variable`, `parameter`, `function`, `method`, `property`, and `namespace`,
  then `entryFunction` for a function bound to a profile entry, `hostMember`
  for a host global or a member of a host type, `symbolSet` for a symbol set
  such as `items`, `symbol` for a declared label read from one, and
  `unknownSymbol` for a label the context does not declare. The modifiers are
  `declaration`, `readonly`, and `defaultLibrary`. Lengths and columns count
  UTF-16 code units, and a string or comment that spans lines is sent once per
  line. A name the analysis cannot resolve gets no token instead of a guess.
- **Document symbols** list every function defined under a name, nested as the
  source nests them. An entry function says so in its `detail`, such as
  `entry on_notice (ctx)`. Incomplete source keeps the functions the parser
  recovered.
- **Definition** jumps to the declaring name of a local or upvalue, or to
  a unique definition of a table field or method in the same document. It
  follows stable aliases and plain quoted keys in constructors and assignments.
  Returned ranges cover the name alone. Unproven definitions, including
  conflicting writes, escaped tables, and host declarations, return `null`.
- **References and highlights** follow the declaration and uses of one local or
  upvalue in source order. They distinguish bindings that share a spelling.
- **Prepare rename** returns the UTF-16 range and current spelling
  (`placeholder`) of the eligible local or upvalue at the cursor. It returns
  `null` for an ineligible target and an error for an invalid byte offset.
- **Rename** rechecks the target, edits one local or upvalue, and returns a
  `WorkspaceEdit`. It fails
  with `analysis.ErrRenameRejected` for anything else, for a new name that is
  not one identifier, and when the renamed text would bind any name
  differently, such as a new name that an inner local or a global already uses.
- **Symbol references** return the sorted locations where the document reads
  one name from one symbol set, as `items.pelt`, `items["pelt"]`, or through a
  local alias of the set. The same label in another set is another symbol.
  References and highlights return the same places from a cursor on either
  spelling. In a plain quoted key, the cursor can touch either edge of the
  name and the returned range covers the name alone.
- **Symbol at position** returns the set, name, UTF-16 name range and whether
  the active declarations include the label. It follows the same resolution
  as symbol references, including local aliases and plain quoted keys.
  Profile constants count as declared. A missing label on a known set still
  returns its identity with `declared: false`. A cursor without a symbol
  identity returns `null`.
