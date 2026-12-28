# Host-aware LuaScript language server

Proposed contract · schema version 1 · first consumer UzirEdit

An editor opens an unsaved Lua chunk under an opaque URI. Typing
`local hunt = ctx.player:quest(quests.hunt)` followed by `hunt:` should offer quest
methods, even before the author finishes the function. Changing a declaration in
the editor should change those answers without touching Lua source or restarting
the server. The same queries must work in a Go host and at a shell prompt.

This document incorporates the UzirEdit world hook requirements. P0 blocks
adoption, P1 is wanted at launch and P2 can follow. Examples describe proposed
interfaces. Existing LuaLS exports and runtime behavior remain compatible.

## Ownership and architecture

- **LuaScript** owns the Lua dialect, live builtins, compiler errors, scope and
  type analysis, general availability and effect rules, query engine and transport.
- **The embedding application** supplies a typed profile and optional trusted Go
  contributors. Uzir's worldscript owns hook contracts, receiver relationships and
  world validation. Its existing display signatures alone cannot supply these types.
- **The editor** owns open text, declarations, connections and UI. It sends context
  and applies edits. Declaring a missing label belongs to the editor. The server
  never edits a world package.

Expose `github.com/cafecito-games/luascript/pkg/analysis` for validated profiles,
immutable document snapshots, typed queries and read-only analysis views.
`pkg/lsp` provides a configurable server with a context-aware Serve operation on
Go streams. Both the stock CLI and a host binary such as `scriptsim lsp` use it.
The dependency direction is CLI → LSP → analysis → runtime/compiler. Keep
`pkg/luascript` free of editor dependencies. External Go users must be able to
build profiles and inspect syntax, bindings, inferred types, ranges and context
without importing internal packages.

Extract the live environment enumeration in `cmd/luascript/describe.go` and
the signature and documentation catalog in `describe_lsp.go` for shared use.
Keep the existing `HostSurface` and LuaLS renderer working. Reuse compatible
field and method metadata via explicit conversion. The empty `handle_types`
array in stock describe output cannot identify a host's types. Never infer a
contract by parsing a display signature or executing a script.

## Profile v1

A profile is static for a server session. The embedding host supplies a Go value
or the CLI reads an explicitly named JSON file before serving. With neither,
use the live sandbox, default compile options and no host declarations. Keep
`describe --json` unchanged. Add mutually exclusive `describe --profile-schema`,
`--context-schema` and `--default-profile` outputs. Publish JSON Schemas and
examples alongside the implementation. Test the Go validator against the same
valid and invalid corpus.

Profile and context each carry integer `schema_version: 1`. This version is
independent of the LuaScript release and host contract level. Readers must
continue to accept earlier valid v1 inputs. Only optional additions with unchanged
defaults fit v1. Older readers reject unknown fields explicitly. Breaking changes
require a new version. Reject duplicate JSON keys, trailing documents, conflicting
names, dangling type/set references, invalid field paths and unsupported versions
with a path and reason. Resolve named types in two passes to permit recursion.

### Example profile

```json
{
  "schema_version": 1,
  "compile": {"reserved_global": false, "max_source_bytes": 16384},
  "sandbox": {"exclude": ["coroutine", "math.random", "math.randomseed"]},
  "symbol_sets": {
    "items": {}, "quests": {}, "options": {},
    "pages": {"constants": [{"name": "end_conversation"}]}
  },
  "globals": {
    "items": {"type": {"set": "items"}},
    "quests": {"type": {"set": "quests"}},
    "options": {"type": {"set": "options"}},
    "pages": {"type": {"set": "pages"}}
  },
  "types": {
    "Context": {"fields": {"player": {"type": "Player"}, "params": {"type": "Params"}}},
    "Params": {},
    "Player": {
      "fields": {"bag": {"type": "Bag"}},
      "methods": {
        "quest": {"params": [{"name": "q", "type": {"symbol": "quests"}}], "returns": ["Quest"]}
      }
    },
    "Bag": {"methods": {
      "take": {
        "params": [{"name": "item", "type": {"symbol": "items"}}, {"name": "count", "type": "integer"}],
        "returns": [], "summary": "Remove items from the bag.",
        "signature": "bag:take(item, count)", "effects": ["mutates-player"]
      }
    }},
    "Quest": {"methods": {
      "advance": {"params": [], "returns": [], "when": {"level": {"min": 3}}}
    }}
  },
  "chunk": {
    "returns": "module",
    "entries": {
      "on_option_chosen": {
        "when": {"kind": {"in": ["npc"]}},
        "params": [{"name": "ctx", "type": "Context"}, {"name": "option", "type": {"symbol": "options"}}],
        "returns": [{"symbol": "pages"}]
      },
      "on_notice": {
        "params": [{"name": "ctx", "type": "Context"}],
        "returns": [], "forbid_effects": ["mutates-player"]
      }
    }
  }
}
```

### Meaning and validation

- Omitted sections default to empty declarations or runtime defaults. A positive
  byte limit can only lower the configured host ceiling. Exclusions remove a live
  global or library member from all editor queries, including known aliases.
  Reject unknown exclusions and attempts to reintroduce excluded builtins.
  `"sandbox": {"modules": true}` states that the host sets a module loader and
  adds `require` to the sandbox catalog of that profile, taking a string and
  returning `dynamic`. It defaults to false, because `require` is `nil` without
  a loader. Reject a profile that sets it and also declares a `require` global
  or excludes `require`. The setting needs luascript v0.11.0 or later; older v1
  readers reject the field. The stock catalog and `describe` never list
  `require`, and the server does not load or infer modules.
  The runtime provides coroutines and seeded randomness. Hosts enforce their own
  runtime restrictions independently of editor diagnostics.
- Types are primitive names (`nil`, `boolean`, `integer`, `number`, `string`),
  named objects, or single-key objects. `{"set":"items"}` is a namespace and
  `{"symbol":"items"}` is an opaque member, distinct from strings and other sets.
  Support `{"optional":"Player"}` for a nullable value,
  `{"union":["integer","string"]}`, `{"list":"Player"}` and
  `{"function":{"params":[],"returns":["boolean"]}}`. Unions have at least two
  distinct alternatives. Integers are assignable to number.
- Globals and dot fields have a type. Colon methods implicitly receive self.
  Function-valued fields use dot calls. Signatures specify ordered named typed
  parameters, trailing optional arguments via `optional: true`, a possible final
  variadic parameter via `variadic: true`, and ordered return types. Empty returns
  means zero results. Optional arguments and nullable values are independent.
  Members may carry summary, Markdown `documentation`, display `signature`,
  `when` and string `effects` tags. Derive omitted display text from typed data.
- A `when` map on a global, member, entry or set requires every key to match.
  Each predicate is either membership in a nonempty homogeneous string, boolean
  or integer list (`in`), or an inclusive integer lower bound (`min`).
  Missing or mistyped active values fail the predicate. Omitted gates always pass.
  The alternative form `any_of` takes a nonempty list of nonempty condition
  maps. At least one map must match in full. A declaration cannot specify
  both forms. For failed alternatives, `unavailable` data identifies each
  failed predicate by its one-based `alternative` number in list order.
- An absent chunk imposes no entry contract. For v1 module hooks, bind entries
  on the returned table, including named declarations and assigned function
  literals. Bind parameter types by position even for renamed parameters.
  Entries are optional unless marked `required: true`. Check required available
  entries, module shape, return arity and types, including definite fallthrough.
  While return syntax is incomplete, provisionally match a unique candidate
  module and avoid guessing between ambiguous tables.
- A module may also declare `entry_variants`, mapping each hook name to a
  nonempty array of entries. Each must specify a nonempty `when` or
  `any_of`. Reject a name also declared in `entries`, more than 64 condition
  maps per variant list or any two variants that could match the same
  document. Two condition maps are disjoint if some shared key accepts
  disjoint values. Only the matching entry supplies a signature, required
  flag and effect policy. If none matches, a definition is unavailable.
  Number its alternatives across all variants in declaration order.
- For a chunk returning a function directly, set `chunk.returns` to
  `"function"` and supply one `chunk.entry` with `params`, `returns` and
  optional `forbid_effects`. As with module signatures, omitted lists are empty.
  The fields `entries`, `entry_variants`, `when`, `any_of` and `required` apply
  only to the module form of the contract. The direct function is always required.
  Bind its parameters by position when every chunk return identifies the
  same function. An unfinished function literal can identify itself, but a
  missing return never selects a local helper. Check the declared results
  and reachable effects as for module entries. The semantic view and
  diagnostics identify this entry as `return`. See the
  [profile](../../pkg/analysis/examples/function-profile.json) and
  [context](../../pkg/analysis/examples/function-context.json) examples.

### Lists of host values

Use `{"list":"Target"}` or `analysis.ListType(analysis.NamedType("Target"))`
in a field, parameter, or result type. The element type can itself be a list
or any other declared type expression. Lists use one-based integer keys and
may be empty. Applying `#` to a known list yields an integer, with no
inferred length. Use `{"optional":{"list":"Target"}}` when the list value
itself may be `nil`. A length expression on that optional type has no
inferred result type.

An integer lookup such as `visible[1]` or `visible[index]` yields
`optional(Target)` even after a length check. Completion and hover use
the element declaration for member access, while the script can check
for `nil` before using an element. An unresolved key or receiver gives
no element type. Ordinary Lua tables and named-field access such as
`obj["ref"]` keep their existing behavior.

The [scout fixture](../../pkg/headless/parity/fixtures/v1/host-list-index-typo)
declares a module entry that receives a typed context. Run it from the
repository root to see the diagnostic for `nearest.reff`.

```sh
fixture=pkg/headless/parity/fixtures/v1/host-list-index-typo
go run ./cmd/luascript diagnose --profile "$fixture/profile.json" --context "$fixture/context.json" "$fixture/source.lua"
```

### Exact strings and finite choices

Use `{"literal":"success"}` for a single allowed string. Combine distinct
literals in a union to declare an enum. The following Go and JSON types
describe the same result of a `tick` entry.

```go
status := analysis.UnionType(
    analysis.LiteralType("success"),
    analysis.LiteralType("failure"),
    analysis.LiteralType("running"),
)
```

```json
{"union":[{"literal":"success"},{"literal":"failure"},{"literal":"running"}]}
```

These are ordinary Lua strings. They have string methods and can be passed
to a `"string"` parameter. An opaque `symbol` still requires a member of its
own set. A literal can be any UTF-8 string, including the empty string.
Matching is case sensitive and compares the bytes after Lua decodes the
source, so `'success'` and `"su\x63cess"` match the same choice. The semantic
view keeps the primitive type of source strings and exposes exact values
through `Value.StringLiteral()`, including known local aliases. Computed
strings and paths that disagree about a value cannot prove a mismatch
against a set of strings.

Completion offers quoted choices in declaration order for arguments, entry
results and either side of `==` and `~=`. Inside a single-line literal, an edit
replaces the whole token and preserves the short quote style. In an unfinished
string it replaces only the text through the cursor. A direct typo with one
closest match gets a quick fix. Aliases are diagnosed at the use without
rewriting the binding.

Use `schema_version: 1` in both profiles and document contexts. Older v1
readers reject the new form explicitly. Check for `literal` in the type
definition printed by `luascript describe --profile-schema` or
`luascript describe --context-schema`. To try different choices for an
argument and an entry result, run the following from the repository root.
Both uses of `"sucess"` should report their own expected set.

```sh
fixture=pkg/headless/parity/fixtures/v1/literal-argument-and-return
go run ./cmd/luascript diagnose --json --profile "$fixture/profile.json" "$fixture/source.lua"
```

### String keys and dynamic values

Declare a key set in the profile for each independent collection of Lua
strings. A function or method can take one required `key` parameter.
Use `value_of` with that parameter's name to select the type of a later
value parameter, a result, or both. Each signature supports one dependent
parameter and one dependent result. The key and value parameters must be
required and non-variadic. The binding is local to the callable signature.
An entry can receive a keyed function as a parameter.

This v1 profile describes a nullable read and a write that excludes `nil`.

```json
{
  "schema_version": 1,
  "key_sets": {
    "private": {"fallback": "closed"},
    "shared": {"fallback": "dynamic"}
  },
  "globals": {
    "get": {"type": {"function": {
      "params": [{"name": "name", "type": {"key": "private"}}],
      "returns": [{"optional": {"value_of": "name"}}]
    }}},
    "set": {"type": {"function": {"params": [
      {"name": "name", "type": {"key": "private"}},
      {"name": "value", "type": {"value_of": "name"}}
    ]}}}
  }
}
```

The document supplies the exact strings and their non-nil value types.
The same string can have a different type in another set or document.

```json
{
  "schema_version": 1,
  "keys": {
    "private": {"steps": "integer"},
    "shared": {"alert_level": "integer"}
  }
}
```

Here `get("steps")` yields `optional(integer)`. Both `set("steps", nil)`
and `set("steps", "two")` report an argument type mismatch. To allow
clearing a value, change the write parameter type to
`{"optional":{"value_of":"name"}}`. To require a non-nil read, use
`{"value_of":"name"}` as the result. These choices apply to every key.

- A `closed` set rejects an undeclared exact string. A typo such as
  `"sptes"` gets a correction when there is a unique closest match.
- A `dynamic` fallback accepts additional strings, with any non-nil value.
  Declared keys keep their specific types. Completion offers only the keys
  declared for the active set, sorted by their UTF-8 bytes.
- A computed key with no exact value leaves the read type unknown.
  A write still respects its nil policy. The analysis follows aliases and
  decoded Lua strings using the same rules as literal types.

Use `{"dynamic":true}` independently for any non-nil Lua value. To allow
an event payload of any shape including `nil`, declare
`{"optional":{"dynamic":true}}`. Other parameters such as a string event
name retain their checks. A missing or unrecognized type is an error.

In Go use `Profile.KeySets` with `KeySet{Fallback: KeyFallbackClosed}` or
`KeyFallbackDynamic`, and `DocumentContext.Keys` of type
`map[string]map[string]Type`. Build the types with `KeyType("private")`,
`ValueOfType("name")`, `OptionalType` and `DynamicType()` in `pkg/analysis`.
Use schema version 1 for both inputs and check for `key_sets` and `keys`
in the published profile and context schemas. Older readers reject
unrecognized fields.

The limits are 128 key sets per profile, 1,024 keys across a document and
256 UTF-8 bytes per key or set name. Set names are Lua identifiers. Keys can
include spaces, punctuation or even the empty string. A key value type
reserves one level of the nesting budget for a nullable parameter or result.
Analysis looks up each exact key directly in its document's map. The host
chooses the active context and handles storage and runtime policy.

Run the [keyed calls fixture](../../pkg/headless/parity/fixtures/v1/keyed-calls)
to see a nullable write, a closed key typo, a shared key mismatch and a
dynamic payload with a mistyped event name.

```sh
fixture=pkg/headless/parity/fixtures/v1/keyed-calls
go run ./cmd/luascript diagnose --json --profile "$fixture/profile.json" --context "$fixture/context.json" "$fixture/source.lua"
```

## Document context v1

```json
{
  "schema_version": 1,
  "conditions": {"kind": "npc", "level": 3},
  "symbols": {
    "items": [{"name": "pelt", "detail": "Wolf Pelt", "documentation": "A quest item."}],
    "quests": [{"name": "hunt"}],
    "options": [{"name": "hand_over"}],
    "pages": [{"name": "thanks"}]
  },
  "fields": {
    "Context.params": {"pelts": {"type": "integer", "detail": "Range 1…10"}}
  }
}
```

Fields extend the named root's dot path for this document only. Display range
details as metadata. Reject collisions with profile fields or constants, duplicate
members, undeclared sets and unresolved paths. Set lists preserve declaration
order. Constants remain available when document lists are empty.

Use `initializationOptions.defaultContext` as the initial complete context,
otherwise use empty v1 context. After didOpen send
`luascript/setDocumentContext` with params `{uri, context}`. Each valid push
replaces the whole context for that open URI. Omitted collections become empty.
Recompute diagnostics and invalidate cached answers even at the same text
version. Ignore identical pushes. For an invalid push retain the last valid
snapshot, send a bounded `window/showMessage` error and never silently substitute
defaults. Reject pushes for unopened documents the same way. Close drops context.

## Analysis guarantees

1. Use the real compiler with the selected options for compile diagnostics.
   Keep recovery separate from executable compilation. The current strict parser
   discards its tree on error. Build a tolerant syntax view with spans and missing
   nodes. Recover at delimiters and statement boundaries with guaranteed progress.
   Retain valid scopes before and after errors, including inside unfinished
   functions, member accesses and calls. Suppress cascades caused by missing nodes.
2. Resolve locals, upvalues, shadowing, lexical declaration order and known
   assignments. Propagate types through field chains, local aliases, calls and
   Lua multiple-result adjustment. Merge branches conservatively. Provide expected
   types from argument position, either side of equality and entry returns.
3. Track tagged calls through receiver and function aliases and statically resolved
   local helpers, including parameters passed by callers. Compute transitive
   summaries to a bounded fixed point for recursive groups. Evaluate each entry's
   policy separately. Report the forbidden operation with related entry and call
   sites, once per entry, operation and forbidden tag. Do not flag a permitted
   caller sharing the helper. Omit forbidden suggestions in known restricted scopes.
4. Dynamic indexing, unknown callees and ambiguous reassignment may yield unknown.
   Preserve proven violations, avoid speculative mismatches and expose incomplete
   analysis when a budget is exhausted. Unknown is never proof of safety. Host
   validation and runtime enforcement remain authoritative.

### Editor results (P0)

| Query | Observable behavior |
| --- | --- |
| Completion | Return a CompletionList with explicit UTF-16 replacement edits covering the identifier or string, stable sortText, kind, labelDetails and inline docs. Respect access style, scope and gates. Include keywords, visible locals, upvalues, globals and library members. Rank expected string literals and symbols first, then lexical proximity, declared set order and stable name tie-breaks. |
| Entry snippets | After `function npc.` suggest only missing, available entries. Insert name, parameters, body tab stop and end. Negotiate snippet support and provide plain text fallback. |
| Signature help | Trigger on opening parenthesis and comma. Select the innermost call and zero-based active parameter, excluding implicit self and commas in strings, comments or nested expressions. |
| Hover | Markdown and precise range with typed signature, summary, documentation, availability and document detail. Return null when unresolved. |
| Diagnostics | Push complete versioned replacements on open, edits and effective context changes. Clear on repair and close. Sort by range, code, message and stable data. |

Every built-in diagnostic carries source `luascript`, severity, message, precise
range, stable string code and object data. Use the offending token or a zero-width
insertion point at EOF. For compiler errors missing a column use the relevant
line, or document start when unlocated. Preserve the compiler message.

| Code | Minimum data |
| --- | --- |
| `compile-error`, `source-limit` | compiler location when present, or limit and actual bytes |
| `unknown-global`, `unknown-member` | name and known receiver type where applicable |
| `unknown-symbol` | set, name and optional suggestion from the same set |
| `unavailable` | name, failed predicates and actual values, or excluded builtin path |
| `forbidden-effect` | entry, effect and member |
| `argument-count`, `argument-type`, `return-type`, `chunk-shape` | expected and actual, plus argument index or entry when applicable |
| `comparison-type` | expected literal choices, actual known string and optional suggestion |
| `missing-entry` | entry |
| `analysis-limit` | exhausted budget |

For `items.pelte`, underline only `pelte`, suggest `pelt` and return
`{"set":"items","name":"pelte","suggestion":"pelt"}`. Use deterministic
edit-distance ranking and suppress poor matches. Unavailable names keep their
specific diagnostic instead of also reporting an unknown name.

## Server contract

Run `luascript lsp [--profile profile.json]` over LSP 3.17 stdio with
Content-Length framing. Reserve stdout for protocol messages and stderr for logs.
Only read explicitly supplied input files. Reject stdin profile paths in server
mode. Never resolve a URI to disk, discover configuration, access the network,
write files, launch tools or execute Lua. This includes non-file URIs such as
`uzirworld-script:/wolf-hunt`. Trusted Go contributors must respect these rules.

- Report `serverInfo.name`, `serverInfo.version` and
  `capabilities.experimental.luascript.commit` matching the build metadata used
  by describe. Advertise supported profile and context versions in the same
  experimental object as `profileVersions` and `contextVersions`. Invalid initial
  profile or defaults fail initialize with InvalidParams, path and supported
  versions. Never start with a broader fallback profile.
- Advertise full sync and UTF-16. Use zero-based lines and UTF-16 code units
  with half-open ranges. Centralize byte, scanner rune and protocol conversions.
  Cover LF, CRLF, non-BMP characters and EOF. Process changes in receive order,
  reject stale text versions and require full replacements. Key snapshots by
  URI, open generation, text version and context revision. Discard late
  diagnostics after edits, replacement, close or reopen.
- Keep input processing independent of analysis. Bound active workers, queued
  work, open bytes, message sizes, nesting, inference work and serialized results.
  Document concrete limits and test each boundary. Reject overload explicitly,
  use isIncomplete for truncated completions and report analysis-limit for
  partial diagnostics. Never silently truncate text. Oversize sources receive
  source-limit and no stale results. Reject malformed requests per JSON-RPC.
  Terminate cleanly on unrecoverable framing errors.
- Honor `$/cancelRequest` and return RequestCancelled for canceled pending work.
  Respond once per request. Serialize writes. Recover panics at task boundaries.
  Respect shutdown and exit, stop on EOF and support restart via normal open and
  context replay. Keep response payloads deterministic regardless of scheduling.
- **P1 contributors** run after builtins in registration order with a cancellation
  context and immutable public analysis view. Support additive diagnostics,
  completion, hover and code actions. Validate ranges, namespace contributor codes
  and sort combined results. A panic fails only that request or diagnostic pass.
  Do not publish partial contributor output. In-process extensions are trusted
  and must cooperate with cancellation.

## Headless queries and shared fixtures

```sh
luascript complete --json --profile p.json --context c.json --offset 42 hook.lua
luascript hover --json --profile p.json --context c.json --offset 42 hook.lua
luascript signature-help --json --profile p.json --context c.json --offset 42 hook.lua
luascript diagnose --json --profile p.json --context c.json hook.lua
```

Profile and context are optional. These subcommands use a file-valued profile
flag. Preserve the existing execution profiling flag on run and test. Accept
source from a path or stdin via `-`. Offset is a zero-based UTF-8 byte offset
in the original source, including CRLF. Accept EOF and reject offsets inside a
rune or outside the source. Emit the raw LSP result or the diagnostics array,
without transport metadata. Exit 0 on successful queries including findings,
2 for invalid inputs and 1 for operational failures with errors on stderr.
Map future P1 queries to the same engine and provide equivalent headless queries.

Publish versioned fixture directories containing `profile.json`, `context.json`,
UTF-8 `source.lua` with one `▮` cursor marker and `case.json` containing
`{"schema_version":1,"query":"complete","expected":"expected.json"}`.
Remove the marker before analysis and derive both offset and LSP position.
Compare full JSON values with array order intact across Go, CLI and LSP using
a snippet-capable client. Include the profile above without any Uzir dependency.

### Adoption tests

Within on_option_chosen use the example context unless stated otherwise.

| Source or change | Expected |
| --- | --- |
| `local hunt = ctx.player:quest(quests.hunt)` then `hunt:▮` | advance offered at level 3, absent at 2. An existing advance call gets unavailable at 2. |
| `local bag = ctx.player.bag` then `bag:take(▮` | items.pelt ranks first and carries Wolf Pelt. After the comma select count. |
| `return ▮` and `option == ▮` | pages and options symbols respectively rank first. |
| `ctx.player.▮` with a missing end | bag is offered and a real compiler error is published. |
| Local helper calls bag:take via its argument | forbidden-effect when reachable from on_notice, allowed from on_option_chosen. |
| Replace items with an empty list for one URI | unknown-symbol appears without a text edit. A second URI retains its own items. |
| Exclude coroutine and math.random | absent in completion, diagnosed in source, unchanged in stock describe. |
| Set `sandbox.modules` | `require` is completed, described and checked for a string argument. Without it, `require` is an unknown-global. |

Run `task ci`, race and fuzz tests for malformed input, cancellation, contributor
panics, stale publications and deterministic replay. Benchmark a representative
16 KiB document on Apple silicon. Record hardware, corpus, sample count and p95
from request to response for each interactive query (target under 50 ms) and
change to diagnostics including debounce (target under 150 ms). Ship one
CGO-disabled binary per Darwin and Linux arm64 and amd64 target with no bundled
interpreter or external server. Verify platform linkage and report required
system libraries. The consuming application handles signing.

## Follow-up features

**P1** adds full semantic tokens with standard types plus entryFunction,
hostMember, symbolSet, symbol and unknownSymbol. Provide typo and missing-entry
quick fixes, entry and local function outlines, local definition, references,
highlight and rename. Expose `luascript/symbolReferences` taking uri, set and name
and returning sorted Location arrays for that document. Declaration edits remain
client-owned. Ship the example profile and contributor integration tests.

**P2** adds parameter hints, folding and selection ranges, documented deterministic
formatting and on-type indentation and end insertion after then, do and function.
Cross-workspace indexing, general Lua type checking and whole-world validation are
outside this project.
