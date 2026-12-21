# Headless query fixtures, layout version 1

Each directory here is one golden fixture: a query, its inputs, and the result
that the Go API (`pkg/headless`), the `luascript` subcommands, and `luascript lsp`
must all return. The package documentation of `pkg/headless/parity` defines the
layout; in short:

| File | Content |
|---|---|
| `profile.json` | Host profile, schema version 1 |
| `context.json` | Document context, schema version 1 |
| `source.lua` | UTF-8 source. A query at a cursor holds the marker `▮` (U+25AE) exactly once; `diagnose` holds none. A query that takes [places in the source](#places-in-the-source) holds one marker per place. |
| `case.json` | `{"schema_version":1,"query":"<name>","expected":"expected.json"}`, plus `"arguments":{...}` for a query that declares arguments, and nothing else |
| `expected.json` | The expected raw result as one JSON value |

`query` is the name of a headless query, which is also its subcommand:

| Query | Cursor marker | Names the document | `arguments` |
|---|---|---|---|
| `complete`, `hover`, `signature-help` | one | no | none |
| `inline-completion` | one, optionally followed by the start and end of the selected range | no | `triggerKind` (1 for explicit or 2 for automatic, required), `selectedText` (string, required with the selected range) |
| `diagnose` | none | no | none |
| `code-actions` | one | yes | none |
| `semantic-tokens`, `document-symbols` | none | no | none |
| `definition` | one | yes | none |
| `prepare-call-hierarchy`, `incoming-calls`, `outgoing-calls` | one | yes | none |
| `references` | one | yes | `includeDeclaration` (boolean, optional, default `false`) |
| `highlight`, `prepare-rename` | one | no | none |
| `rename` | one | yes | `newName` (string, required) |
| `symbol-references` | none | yes | `set` and `name` (strings, required) |
| `symbol-at-position` | one | no | none |
| `folding-ranges` | none | no | none |
| `selection-ranges` | one or more places | no | none |
| `inlay-hints` | none, the start, or the start and end of the range | no | `inlayTypeHints` (optional boolean, passed to the server at initialization) |
| `format` | none | no | `insertSpaces` (boolean) and `tabSize` (integer), both optional |
| `format-range` | none, the start, or the start and end of the range | no | as `format` |
| `format-ranges` | zero or more start,end pairs | no | as `format` |
| `format-on-type` | one | no | `ch` (string, optional, default `"\n"`), and as `format` |

The marker is removed before analysis. Its byte offset is the `--offset` of the
command line, and the same place in zero-based lines and UTF-16 code units is
the position of the language server request. Results are compared as JSON
values: whitespace and the order of object members do not matter, the order of
every array does. The call hierarchy fixtures prepare a real item before
sending an incoming or outgoing request. The comparison omits the opaque
`data` member on the returned call hierarchy items.

### Arguments

`arguments` is an optional member added to layout version 1. It is an object
with one member per argument the query declares, keyed by the name the language
server request uses for it:

```json
{"schema_version":1,"query":"rename","arguments":{"newName":"total"},"expected":"expected.json"}
```

A case without the member reads exactly as before, so fixtures written before
the addition are unchanged. A reader rejects a member the query does not
declare, a value of another JSON type, a member given twice, and a case that
leaves out a required argument. A reader from before the addition rejects
`arguments` as an unknown member, and the query as an unknown query, instead of
running it without its inputs. Each argument is one flag of the subcommand
(`newName` is `--new-name`, `includeDeclaration` is `--include-declaration`,
`set` is `--set`, `name` is `--name`); `luascript <query> --help` lists them.

### Places in the source

Some queries take places in the source beyond a cursor: the positions of
`selection-ranges`, the two ends of the range of `inlay-hints` and
`format-range`, and the start,end pairs of `format-ranges`. Such an argument is never a member of `arguments`. Like the
cursor it is a `▮` marker in `source.lua`, which is a further addition to
layout version 1: no fixture written before it has such a query, so none
changes.

The markers are given out in the order they stand in the source:

1. the first to the cursor, when the query has one;
2. then one to each single place the query declares, in declaration order
   (`start`, then `end`);
3. then all that remain to an argument that takes several places
   (`positions` or `ranges`).

A source with fewer markers leaves the last arguments absent: an `inlay-hints`
fixture without markers asks about the whole source, and one marker gives the
start of a range that runs to the end. A `format-ranges` fixture without
markers selects no lines. A missing required place, a marker no
argument takes, and a place written into `arguments` are rejected. Every marker
is removed before analysis, and each offset counts the bytes of the source
without any marker. On the command line a place is a byte offset (`--start`,
`--end`) and several are separated by commas (`--offsets 24,30,32`); the
language server gets each as a position.

A query that names the document in its result names it by the fixture's URI,
`luascript-fixture:/<directory>`. That is the URI the language server opens
the source under and the `--uri` of the command line. It is an opaque name that
nothing reads.

A language server gets the same result when its client announces snippet
support, inline completions, Markdown, parameter label offsets, nested symbols
and rename preparation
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
| `keyed-calls` | diagnose | A key selects the write type through an alias. Additional dynamic keys and an event payload accept tables |
| `keyed-completion` | complete | Only private keys appear in an unfinished read |
| `keyed-correction` | code-actions | The correction for an undeclared private key preserves the quote style |
| `keyed-hover` | hover | A local holds the nullable result selected by its key |
| `literal-argument-and-return` | diagnose | A module profile gives `order` and `tick` distinct choices for the same misspelling |
| `literal-incomplete-argument` | complete | An unfinished argument offers only the allowed strings and leaves the closing parenthesis untouched |
| `literal-return-correction` | code-actions | A decoded typo after an emoji gets a single-quoted correction inside its parentheses |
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
| `entry-variants-code-actions` | code-actions | The missing hook fix uses the active variant's parameter list |
| `entry-variants-diagnose` | diagnose | Shared scripts at level 4 cannot mutate the player or use poses |
| `returned-function-fields` | complete | The named function returned by the chunk receives the document's argument fields |
| `returned-function-hover` | hover | An anonymous returned function receives the declared type of `threshold` |
| `returned-function-diagnostics` | diagnose | Field typos and a wrong result type point to the original Lua source |
| `typed-state` | diagnose | A directly returned function uses list elements, document keys, argument fields and literal results together |
| `typed-state-errors` | diagnose | The same profile identifies a bad key, wrong write type, field typos and a misspelled result |
| `host-list-index-completion` | complete | `visible[1].▮` offers `ref` from the scout profile's `Target` type |
| `host-list-index-hover` | hover | `nearest.ref` has type `string` through an integer variable index in the scout profile |
| `host-list-index-typo` | diagnose | The scout profile accepts `nearest.ref` and suggests `ref` at the range of `reff` |
| `default-profile-string-members` | complete | The default profile and empty context: `string.▮` |
| `default-profile-unknown-global` | diagnose | The default profile and empty context: `unknown-global` |

The navigation fixtures use the default profile and the empty context
(`{"schema_version": 1}`) where they need no host declarations. The
`symbol-references-*`, `references-*-at-cursor` and
`highlight-*-at-cursor` fixtures use the example profile with a context
that declares the label `pelt` in all four symbol sets.

| Fixture | Query | What it pins down |
|---|---|---|
| `semantic-tokens-every-type` | semantic-tokens | A source that uses every token type of the legend, standard and custom |
| `semantic-tokens-utf16-multiline-crlf` | semantic-tokens | UTF-16 lengths and deltas after non-BMP characters, and a long string and a long comment split per line over CRLF |
| `semantic-tokens-missing-end` | semantic-tokens | Incomplete source is still classified |
| `document-symbols-entries-and-locals` | document-symbols | Entry functions, local functions, a method and nested functions |
| `document-symbols-missing-end` | document-symbols | The outline of the same incomplete source: an unterminated entry and a function without a name |
| `document-symbols-none` | document-symbols | No named function: `[]` |
| `document-symbols-string-key-entry` | document-symbols | An entry assigned under a string key and a constructor field with a string key are outlined; computed keys are not |
| `document-symbols-unnamed-method` | document-symbols | `function npc:` without its method name is not a function named `npc`: `[]` |
| `call-hierarchy-prepare-method` | prepare-call-hierarchy | A colon call through a receiver alias selects the method declaration |
| `call-hierarchy-prepare-unresolved` | prepare-call-hierarchy | A builtin has no named function declaration in the draft |
| `call-hierarchy-incoming-aliases` | incoming-calls | A caller groups its direct call and alias call in UTF-16 order after an emoji on a CRLF line |
| `call-hierarchy-outgoing-hook` | outgoing-calls | An unrestricted hook declared under a string key groups two calls to the same helper |
| `definition-shadowed-local` | definition | The inner of two locals of one spelling, without its `<const>` attribute |
| `definition-upvalue` | definition | A local read from a nested function |
| `definition-document-method` | definition | A colon call jumps to the method name on the declaration |
| `definition-document-field` | definition | A dot read jumps to the constructor field name |
| `definition-document-field-alias` | definition | A quoted key read through an alias jumps to the assignment name after emoji and CRLF |
| `definition-ambiguous-field-null` | definition | A constructor field and a second write through an alias return `null` |
| `definition-host-global-null` | definition | The client owns host declarations: `null` |
| `definition-declared-global-null` | definition | A name read under `global x` is the global, not the outer local of that spelling: `null` |
| `references-outer-local` | references | The outer local only, not the parameter, the inner local, the field, the string or the comment of the same spelling |
| `references-with-declaration` | references | The same with `includeDeclaration` |
| `references-parameter-explicitly-without-declaration` | references | `includeDeclaration` stated as `false` |
| `references-stop-at-declared-global` | references | An outer local, without the read of the same spelling under `global x` in a nested function |
| `references-symbol-at-cursor` | references | A dot member under the cursor lists what `symbol-references` lists |
| `references-quoted-symbol-at-cursor` | references | The same symbol under a plain double-quoted key |
| `highlight-reads-and-writes` | highlight | Declaration and assignment are writes, the rest reads |
| `highlight-symbol-at-cursor` | highlight | A dot member reached through a local alias of its set |
| `highlight-quoted-symbol-at-cursor` | highlight | A plain single-quoted key reached through a local alias of its set |
| `highlight-keyword-empty` | highlight | Nothing resolves on a keyword: `[]` |
| `rename-outer-local` | rename | Edits for one binding, leaving shadowing locals, strings and comments alone |
| `prepare-rename-after-emoji-crlf` | prepare-rename | The upvalue's exact occurrence and current spelling before the matching rename |
| `prepare-rename-field-null` | prepare-rename | A field cannot be renamed |
| `rename-after-emoji-crlf` | rename | Edit ranges after non-BMP characters with CRLF line endings |
| `rename-to-the-same-name-null` | rename | Nothing to change: `null` |
| `symbol-references-items-pelt` | symbol-references | `items.pelt`, through an alias and as `items["pelt"]`, and not the same label in three other sets or on a document table |
| `symbol-references-quests-pelt` | symbol-references | The same label in another set is another symbol |
| `symbol-references-undeclared-label` | symbol-references | A label the context does not declare is found by how it is written |
| `symbol-references-none` | symbol-references | A declared set and a name nothing reads: `[]` |
| `symbol-at-position-quoted-alias` | symbol-at-position | A plain quoted key through a local alias, with a UTF-16 name range after a non-BMP character |
| `symbol-at-position-undeclared-label` | symbol-at-position | A missing label on a known set yields its identity with `declared: false` |
| `symbol-at-position-constant` | symbol-at-position | A profile constant is declared |
| `symbol-at-position-dynamic-key-null` | symbol-at-position | A variable used as a key yields `null` |

The structural editing and formatting fixtures use the example profile and
context. A format fixture expects the `TextEdit` array, not the formatted
text.

| Fixture | Query | What it pins down |
|---|---|---|
| `folding-ranges-blocks-tables-comments` | folding-ranges | Function, clause, table, argument list, long string, long comment and a run of line comments; one range a start line |
| `folding-ranges-missing-end` | folding-ranges | Incomplete source folds the closed loop and not the constructs without an `end` |
| `selection-ranges-nested` | selection-ranges | Three markers: from a name out to the document, from a keyword, and at the end of the source |
| `selection-ranges-after-emoji-crlf` | selection-ranges | A comment and a string after non-BMP characters with CRLF line endings |
| `inlay-hints-host-and-local-calls` | inlay-hints | Host, local and builtin calls skip receivers and arguments named like their parameter. Only the first named vararg gets a hint |
| `inlay-hints-in-range-after-emoji-crlf` | inlay-hints | Two markers bound the range to one line, after a non-BMP character with CRLF |
| `inlay-hints-mixed-host-types-and-parameters` | inlay-hints | Mixed kinds in a range over CRLF, with optional and multiple results, a shadowed binding and a named vararg |
| `format-indents-with-tabs` | format | Indentation, continuation lines, operators, tables and comments with the default tab |
| `format-two-spaces-crlf-keeps-strings-and-comments` | format | Two spaces a level over CRLF; strings, long strings, comments and their inner whitespace untouched |
| `format-already-formatted` | format | Formatted text: `[]` |
| `format-missing-end-no-edits` | format | Incomplete source is not laid out: `[]` |
| `format-range-two-lines` | format-range | Two markers: only the two lines between them change, with four spaces |
| `format-range-from-marker-to-end` | format-range | One marker: the range runs to the end of the source |
| `format-ranges-disjoint-after-emoji-crlf` | format-ranges | Disjoint selections, one ending at column zero after an emoji and one caret, over CRLF |
| `format-ranges-empty` | format-ranges | No markers: `[]` |
| `format-on-type-inserts-end-after-function` | format-on-type | A line break after a parameter list indents the line and inserts `end` |
| `format-on-type-end-already-there` | format-on-type | The same with the `end` present: indentation only, no second `end` |
| `format-on-type-nested-then-spaces-crlf` | format-on-type | A `then` inside a function that has its `end`: the inner `end` is inserted, with spaces and CRLF |
| `format-on-type-inside-long-comment` | format-on-type | A line break inside a comment: `[]` |
| `format-on-type-inside-long-string` | format-on-type | A line break inside a string: `[]` |
| `format-on-type-malformed-source` | format-on-type | An unfinished string above: the line is indented and no `end` is inserted |
| `format-on-type-other-character` | format-on-type | Any typed text but a line feed: `[]` |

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

A query with arguments takes them as flags, and one that names the document
takes the fixture's URI:

```sh
cd pkg/headless/parity/fixtures/v1/rename-outer-local
offset=$(perl -0777 -ne 'print index($_, "\xe2\x96\xae")' source.lua)
perl -0777 -pe 's/\xe2\x96\xae//' source.lua |
  luascript rename --profile profile.json --context context.json --offset "$offset" \
    --uri luascript-fixture:/rename-outer-local --new-name total -
```

A query that takes places gets each marker's offset. This prints the offsets of
all markers, in order, as the bytes of the source without markers count them:

```sh
cd pkg/headless/parity/fixtures/v1/selection-ranges-nested
offsets=$(perl -0777 -ne '$n = 0; while (/\xe2\x96\xae/g) { push @o, $-[0] - 3 * $n++ } print join(",", @o)' source.lua)
perl -0777 -pe 's/\xe2\x96\xae//g' source.lua |
  luascript selection-ranges --profile profile.json --context context.json --offsets "$offsets" -
```

A fixture without a marker has its source read as it is:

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
