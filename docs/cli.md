# CLI

[← README](../README.md)

- [JSON reports](#json-reports)
- [Testing embedded scripts](#testing-embedded-scripts)

```sh
luascript -e 'return 1 + 2'
luascript script.lua
luascript check --json script.lua
printf 'return 1 + 2\n' | luascript run --json -
luascript run --json --max-execution-units 500 -e 'while true do end'
luascript test script.lua --cases cases.json --json
luascript describe --json
luascript describe --luarc > .luarc.json
luascript describe --definitions > luascript.meta.lua
luascript describe --definitions --surface surface.json > workspace.meta.lua
luascript describe --profile-schema > profile.v1.schema.json
luascript describe --context-schema > document-context.v1.schema.json
luascript describe --default-profile
luascript lsp --profile profile.json
luascript complete --json --profile profile.json --context context.json --offset 42 hook.lua
luascript diagnose --json --profile profile.json --context context.json hook.lua
luascript -version
```

`check` compiles source with the same compiler used by the embedding API.
`run` evaluates the chunk and prints each return value one per line (tables and
functions print only their Lua type; add `--json` to see table contents,
`usage`, and `limits`). `test` compiles once and calls the function returned by
the chunk with a fresh environment and quota budget per case. `describe` lists
the installed binary's build metadata (`version`, `commit`, `build_date`), Lua
version, globals, library members, compiler defaults, and quota defaults. It
also supports `--luarc` to emit a Lua Language Server `.luarc.json` snippet
disabling absent or partial Lua 5.5 builtins and `--definitions` to emit a
`---@meta` Lua definitions file for the live sandbox surface (optionally
combined with `--surface <file | ->` to include host-injected globals,
functions, enums, and handles in one workspace file; mutually exclusive with
`--json`). Embedders can also generate host definitions directly in Go via
`luascript.RenderDefinitions(surface, options)` with live `*luascript.HandleType`
values. `--profile-schema` and `--context-schema` print the JSON Schemas for
version 1 [host profiles and document contexts](analysis.md),
and `--default-profile` prints the profile analysis uses when a host supplies
none. The six `describe` output modes are mutually exclusive. `lsp` runs the
[language server](language-server.md) over stdin and stdout. `complete`, `hover`,
`signature-help`, `diagnose`, `code-actions`, `semantic-tokens`,
`document-symbols`, `definition`, `references`, `highlight`, `prepare-rename`, `rename`,
`symbol-references`, `symbol-at-position`, `prepare-call-hierarchy`, `incoming-calls`, `outgoing-calls`,
`folding-ranges`, `selection-ranges`, `inlay-hints`, `format`, `format-range`,
`format-ranges`, and `format-on-type` are the
[headless queries](headless-queries.md), which print
what the language server would answer for one source text. A script file with
one of those names runs with `luascript run <name>`.

Pass a source path, `-` for stdin, or `-e <source>` to `check`, `run`, or `test`.
Quote inline source with the shell's usual quoting rules.

| Flag | Applies to | Purpose |
|---|---|---|
| `-e <source>` | `check`, `run`, `test` | Use a Lua source string |
| `-max-source-bytes` | `check`, `run`, `test` | Source size limit in bytes |
| `-reserved-global` | `check`, `run`, `test` | Treat Lua 5.5 `global` as a reserved keyword |
| `-module-root <directory>` | `check`, `run`, `test` | Resolve `require()` modules from this directory |
| `-profile` | `run`, `test` | Attribute execution units and allocated memory to Lua source lines |
| `-max-execution-units` | `run`, `test` | Metered execution unit limit |
| `-max-memory-bytes` | `run`, `test` | Metered guest allocation limit in bytes |
| `-seed` | `run`, `test` | Host PRNG seed (`uint64`, default `0`) for `math.random` |
| `-strict` | `run` (including no-subcommand form) | Run with a strict VM (`NewStrictVM`), rejecting unsupported return values |
| `--cases <file>` | `test` | Test fixtures as JSON. Use `-` to read fixtures from stdin when the Lua source comes from a file or `-e`. |
| `--json` | all (including `--help` and `help`) | Write one JSON report to stdout |
| `--luarc` | `describe` | Emit a Lua Language Server (`.luarc.json`) configuration disabling absent or partial builtins |
| `--definitions` | `describe` | Emit Lua Language Server (`---@meta`) type definitions for the sandbox surface |
| `--surface <file>` | `describe --definitions` | Host surface JSON (or `-` for stdin) to include alongside sandbox definitions |
| `--profile-schema` | `describe` | Emit the JSON Schema for version 1 host profiles |
| `--context-schema` | `describe` | Emit the JSON Schema for version 1 document contexts |
| `--default-profile` | `describe` | Emit the host profile used when none is supplied |
| `--profile <file>` | `lsp`, headless queries | Host profile JSON for the session or query. On `run` and `test`, `--profile` is the boolean that turns on execution profiling. |
| `--context <file>` | headless queries | Document context JSON, validated against the profile |
| `--offset <bytes>` | `complete`, `hover`, `signature-help`, `code-actions`, `definition`, `references`, `highlight`, `prepare-rename`, `rename`, `symbol-at-position`, `prepare-call-hierarchy`, `incoming-calls`, `outgoing-calls`, `format-on-type` | Zero-based UTF-8 byte offset of the cursor in the source |
| `--uri <uri>` | `code-actions`, `definition`, `references`, `rename`, `symbol-references`, `prepare-call-hierarchy`, `incoming-calls`, `outgoing-calls` | Name of the document in the printed edits, locations, and hierarchy items (default `luascript-headless:/source`); never resolved or read |
| `--include-declaration` | `references` | Include the declaration of the local |
| `--new-name <name>` | `rename` | The name to give the local |
| `--set <set>`, `--name <name>` | `symbol-references` | The symbol set and the symbol to find |
| `--offsets <a,b,...>` | `selection-ranges` | Zero-based UTF-8 byte offsets to select around, separated by commas |
| `--offsets <start,end,...>` | `format-ranges` | Start,end pairs of zero-based UTF-8 byte offsets for up to 1,024 ranges (default: an empty list) |
| `--start <bytes>`, `--end <bytes>` | `inlay-hints`, `format-range` | Byte offsets of the range (default: the whole source) |
| `--type-hints` | `inlay-hints` | Add inferred host object types after stable local names |
| `--insert-spaces`, `--tab-size <n>` | `format`, `format-range`, `format-ranges`, `format-on-type` | Indent with `n` spaces (1 to 16) a level instead of one tab |
| `--ch <text>` | `format-on-type` | The typed text (default: a line feed, the only one with an effect) |
| `-version` | `luascript -version` (no subcommand) | Print version information and exit |

## JSON reports

`--json` writes one document on success or failure (including `--help --json`,
which emits a `help` string and exits `0`). The report contains
`schema_version` (currently `1`), `command`, and `ok`. Use the exit status for
success or failure (`0` for success, `1` for an operation failure, `2` for
invalid invocation) and `diagnostics[].code` for details. Compile diagnostics
include `file`, `line`, and `column` when available. Runtime diagnostics include a
Lua `traceback` when available. `check`, `run`, and `test` always include
`limits` (even on flag-parse failure), and `run` reports `usage` even when
execution fails.

For `test`, each entry in `cases[]` has `name`, `ok`, `limits`, `usage`, and
optionally `returns`, `error`, and `diagnostics`. `error` records the failure
raised by execution or return encoding, while `diagnostics` lists every reason
the case failed.

| `diagnostics[].code` | Meaning |
|---|---|
| `usage` | Invalid CLI flags, arguments, or subcommand invocation |
| `invalid_limits` | One or more configured resource limits are invalid |
| `read_source` | Failed to read the Lua source file or stdin |
| `source_too_large` | Lua source exceeds `MaxSourceBytes` |
| `compile_error` | Syntax or compilation error in Lua source |
| `runtime_error` | Execution failure raised by Lua code or a host callback |
| `execution_limit_exceeded` | Script exhausted its `MaxExecutionUnits` budget |
| `memory_limit_exceeded` | Script exhausted its `MaxMemoryBytes` budget |
| `not_callable` | Chunk did not return a Lua function |
| `nesting_too_deep` | Value crossing the host boundary exceeded the 32-level nesting limit |
| `unsupported_value` | Value cannot be represented without loss (function, sparse/mixed-key table, non-UTF-8 table key, cyclic/shared table) |
| `invalid_cases` | Test fixture file failed JSON parsing or schema validation |
| `expected_error` | (`test`) Expected error code did not occur or did not match |
| `return_mismatch` | (`test`) Returned values did not match expected `returns` |
| `unexpected_mock_call` | (`test`) Mock called unexpectedly, out of order, or with wrong/invalid arguments |
| `missing_mock_call` | (`test`) Script finished without making all expected mock calls |

Return values appear in order in `returns` with explicit `type` and `value`
fields. Lua `nil` uses JSON `null`, integers use decimal strings so all 64 bits
survive JSON parsing, and floats use JSON numbers or the strings `NaN`, `+Inf`,
and `-Inf`. Binary strings use `"encoding":"base64"`. Dense 1-indexed Lua
tables are lists. Empty tables and tables with UTF-8 string keys appear as JSON
objects whose every value is itself a nested `{"type","value"}` entry. The
`type` field is one of `nil`, `boolean`, `integer`, `float`, `string`, `table`,
or `list`. Note that `float` and `list` are report-specific names: the Go
`ValueKind.String()` method returns `number` and `table` for those kinds.
Functions, sparse or mixed-key tables, non-UTF-8 table keys, and cyclic or
shared tables produce `unsupported_value` diagnostics.

## Testing embedded scripts

For a script that returns `function(ctx, args)` and calls `ctx.retreat()` when
HP is low, save cases like these and run `luascript test retreat.lua --cases cases.json`.

```json
{
  "cases": [
    {
      "name": "low HP requests retreat",
      "args": [{"hp": 20, "retreat": {"$mock": "retreat"}}, {"retreat_hp": 30}],
      "calls": [{"mock": "retreat", "args": [], "returns": [true], "execution_units": 25}],
      "returns": ["running"]
    },
    {
      "name": "healthy mob keeps fighting",
      "args": [{"hp": 80, "retreat": {"$mock": "retreat"}}, {"retreat_hp": 30}],
      "returns": ["failure"]
    }
  ]
}
```

Each case needs a unique non-blank `name` and **exactly one** of a `returns`
array or an expected `error` code such as `execution_limit_exceeded`. Optional
`args` supplies positional arguments, `globals` supplies fields for the call
environment, `limits` can override `execution_units` and `memory_bytes`, and
`seed` sets an optional `uint64` PRNG seed for that case (overriding `--seed`).
Unknown keys are rejected — the file accepts only `cases[]` with `name`, `args`,
`globals`, `limits`, `seed`, `calls`, `returns`, and `error`; there is no comment field.
The file must contain exactly one JSON document, at least one case, unique
non-blank `name`s, and at most 10 MiB.

JSON objects and arrays become read-only Lua tables. Use JSON integer literals
for Lua integers and decimals or exponents for Lua floats. JSON `null` becomes
Lua `nil`. In an object, a `null` value leaves that key absent. In an **input**
array (`args`, `globals`), a `null` produces a hole, so the Lua table is sparse
and `ipairs`/`#` will not see past it — prefer omitting the element. In an
**expectation** array (`returns`, `calls[].args`), trailing `null`s are dropped
and an interior `null` is rejected as `invalid_cases`.

Declare mock functions in `args` or `globals` with `{"$mock":"name"}`.
`calls` lists the expected mock invocations in order; every `calls[].mock` must
name a `$mock` declared in that case's `args` or `globals`. Each entry can assert
`args`, supply `returns`, and charge `execution_units` or `memory_bytes`.
Omitted arrays default to empty. Unexpected, out-of-order, or missing calls
fail the case. The command runs every case and exits nonzero if any fail.
