<div align="center">

# luascript

**Lua 5.5 for untrusted game and application scripts — pure Go, deterministic, bounded by quotas you set, and resumable when a script needs longer than your frame.**

[![PR Checks](https://github.com/cafecito-games/luascript/actions/workflows/pr-checks.yml/badge.svg?branch=main)](https://github.com/cafecito-games/luascript/actions/workflows/pr-checks.yml)
[![Release](https://github.com/cafecito-games/luascript/actions/workflows/release.yml/badge.svg)](https://github.com/cafecito-games/luascript/actions/workflows/release.yml)
[![Latest release](https://img.shields.io/github/v/release/cafecito-games/luascript?sort=semver&label=release)](https://github.com/cafecito-games/luascript/releases/latest)
[![Go Reference](https://pkg.go.dev/badge/github.com/cafecito-games/luascript.svg)](https://pkg.go.dev/github.com/cafecito-games/luascript/pkg/luascript)
[![Go version](https://img.shields.io/github/go-mod/go-version/cafecito-games/luascript)](go.mod)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)

[Install](#install) · [Agent skill](#agent-skill) · [Quick start](#quick-start) · [Quotas](#quotas) · [Per-frame execution](#per-frame-execution) · [Host values](#host-values) · [CLI](#cli) · [VS Code](docs/vscode.md) · [Lua surface](#lua-surface) · [Conformance](#conformance) · [Performance](#performance)

</div>

---

`luascript` embeds Lua 5.5 in Go programs that have to run scripts they do not
trust: mod files, designer-authored AI behaviors, player-written automation,
rules shipped as content rather than code. It compiles once, runs many times in
pooled VMs, meters every execution against explicit limits, and produces the
same result on every machine and every run.

When a script needs more than the budget you gave it, you do not have to choose
between killing it and letting it overrun the frame: **suspend it at the limit
and resume it on the next tick**, and it returns exactly what an uninterrupted
run would have. No other Lua implementation for Go offers this — in every one of
them, exhausting a budget is terminal.

It is a focused derivative of [arnodel/golua](https://github.com/arnodel/golua):
the language and compiler stay, everything that can escape the sandbox or make
a run unrepeatable is gone.

```go
chunk, _ := luascript.Compile("lua:retreat", source, luascript.CompileOptions{})
vm, _ := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})

result, err := vm.Call(chunk, luascript.CallOptions{}, mobContext, behaviorArgs)
// err is ErrExecutionLimitExceeded if the script loops forever.
// result.Usage says what the script actually cost.
```

### Why not a general-purpose Lua binding?

| | Typical embedded Lua | `luascript` |
|---|---|---|
| Runaway script | hangs the frame, or needs a debug hook you wire yourself | `ErrExecutionLimitExceeded` at a limit you declared |
| Memory growth | bounded by the process | metered per execution, `ErrMemoryLimitExceeded` |
| Same input, same output? | pointer-dependent `tostring`, map iteration order, wall-clock RNG | deterministic: stable object IDs, sorted materialization, host-seeded PRNG |
| Reach outside the sandbox | `io`, `os`, `debug`, filesystem `require`, bytecode loading | none of it is compiled in; `require` resolves only through a loader you supply |
| Toolchain | CGO, a C compiler, a cross-compilation story | `CGO_ENABLED=0`, standard library only |
| Leftover state between runs | shared globals, mutated stdlib | fresh `_ENV` per call, frozen libraries |
| Script needs longer than one frame | kill it, or overrun the frame | suspend at the budget, resume next frame, identical result |
| Cost of a host callback the script triggers | unmetered | charged to the script with `ChargeExecution`/`ChargeMemory` |

Four properties carry the design:

- **Bounded.** Source size (`16 KiB`), metered execution units (`10,000`), and
  metered guest allocations (`128 KiB`) are enforced by default and configurable
  per VM, alongside a fixed 32-level value nesting depth cap at the host
  boundary. A script cannot spend more than you allow.
- **Deterministic.** No `//go:linkname` hooks, monotonic object IDs for
  reference hashing and `tostring()`, sorted map materialization across the
  Go/Lua boundary, host-seeded xoshiro256** PRNG for `math.random` (no
  `crypto/rand` or wall-clock seeding), no GC-timed `__gc` callbacks. The same
  chunk and the same inputs replay identically.
- **Resumable.** A call that exhausts its execution-unit budget can come back
  as a `*luascript.Suspended` instead of an error, and continue on a later
  frame with a fresh slice. A host callback that genuinely waits can refresh
  the budget with `HostCall.Renew`, so limits bound the work between waits
  rather than the whole call.
- **Isolated.** Compile to an immutable `*luascript.Chunk` at load time, then
  execute it in pooled single-threaded VMs with a fresh `_ENV` and frozen
  standard libraries on every call. One script cannot leave anything behind for
  the next.

## Install

Install the LuaScript CLI for [Linux](#linux), [macOS](#macos-with-homebrew)
or [Windows](#windows). Open a new terminal and run `luascript -version`
to check the installation.

**Using [VS Code](docs/vscode.md)?** The language server was added after
v0.7.1. If `luascript lsp --help` doesn't list `--profile`,
[install from the main branch](#install-with-go).

### Linux

From the [latest release](https://github.com/cafecito-games/luascript/releases/latest),
download the archive ending in `linux_amd64.tar.gz` for x86-64 or
`linux_arm64.tar.gz` for ARM64. Run these commands in a directory containing
just that download.

```sh
mkdir -p "$HOME/.local/bin"
tar -xzf luascript_*_linux_*.tar.gz -C "$HOME/.local/bin" luascript
```

Make sure `$HOME/.local/bin` is on your `PATH`.

### macOS with Homebrew

Install the LuaScript cask with [Homebrew](https://brew.sh/).

```sh
brew install --cask cafecito-games/tap/luascript
```

The [latest release](https://github.com/cafecito-games/luascript/releases/latest)
also includes `darwin_arm64.tar.gz` archives for Apple silicon and
`darwin_amd64.tar.gz` archives for Intel Macs.

### Windows

1. Download the archive ending in `windows_amd64.zip` for x64 or
   `windows_arm64.zip` for ARM64 from the
   [latest release](https://github.com/cafecito-games/luascript/releases/latest).
2. Extract `luascript.exe` into a folder such as `C:\Tools\LuaScript`.
3. Open **Edit environment variables for your account** from Start.
   Under **User variables**, select **Path → Edit → New** and add the folder
   containing `luascript.exe`. Restart any open terminals and editors.

### Install with Go

With Go 1.27 or later, install the CLI from the main branch for unreleased
features, or replace `@main` with `@latest` for the latest release.

```sh
go install github.com/cafecito-games/luascript/cmd/luascript@main
```

Put the directory printed by `go env GOBIN` on your `PATH` before any older
LuaScript installation. If the output is empty, use the `bin` directory
under the path printed by `go env GOPATH`. Restart VS Code if it was open.

### Go library

To embed LuaScript in a Go application, run this in your module directory.

```sh
go get github.com/cafecito-games/luascript
```

### Agent skill

Install the [luascript skill](skills/luascript/SKILL.md) from the project where
your coding agent writes Lua. It covers idiomatic Lua, the sandboxed runtime,
and how to validate scripts and mock host calls with the CLI.

```sh
npx skills add cafecito-games/luascript --skill luascript
```

For a local checkout, pass its path as the source to `npx skills add`. Install
the CLI separately using the instructions above to run the skill's checks.

## Quick start

A designer writes a retreat behavior. The host decides what it can see, what it
can do, and what it may spend.

```go
package main

import (
	"fmt"
	"log"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

func main() {
	source := []byte(`
		return function(ctx, args)
			if ctx.hp < args.retreat_hp and ctx.retreat() then
				return "running"
			end
			return "failure"
		end
	`)

	chunk, err := luascript.Compile("lua:retreat", source, luascript.CompileOptions{})
	if err != nil {
		log.Fatal(err)
	}

	vm, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.DefaultLimits(),
	})
	if err != nil {
		log.Fatal(err)
	}

	retreated := false
	ctx := luascript.FrozenTable(map[string]luascript.Value{
		"hp": luascript.Int(20),
		"retreat": luascript.Func("retreat", func(call *luascript.HostCall) ([]luascript.Value, error) {
			call.ChargeExecution(25)
			retreated = true
			return []luascript.Value{luascript.Bool(true)}, nil
		}),
	})
	args := luascript.FrozenTable(map[string]luascript.Value{
		"retreat_hp": luascript.Int(30),
	})

	result, err := vm.Call(chunk, luascript.CallOptions{}, ctx, args)
	if err != nil {
		log.Fatal(err)
	}

	status, _ := result.First().AsString()
	fmt.Printf("status=%s retreated=%v cpu=%d mem=%d\n",
		status, retreated, result.Usage.ExecutionUnits, result.Usage.MemoryBytes)
}
```

`Compile` is the load-time step and the result is immutable and reusable.
`vm.Call` invokes a chunk that returns a function; `vm.Eval` runs a chunk for
its own return values.

A compiled chunk can be cached between process starts with
`Chunk.MarshalBinary` and `LoadChunk`, which verifies the bytecode and its
checksum before accepting it; a chunk that fails either is rejected with
`ErrInvalidChunk`. Loaded chunks always execute bounds-checked, whatever
`VMOptions.UncheckedBytecode` says.

## Quotas

Limits are declared, enforced, and reported. Nothing is best-effort.

```go
limits := luascript.Limits{
	MaxSourceBytes:    4 * 1024,
	MaxExecutionUnits: 2_000,
	MaxMemoryBytes:    64 * 1024,
}

vm, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
```

| Limit | Default | Exceeded by |
|---|---|---|
| `MaxSourceBytes` | `DefaultMaxSourceBytes` (16 KiB) | `Compile` → `ErrSourceTooLarge` |
| `MaxExecutionUnits` | `DefaultMaxExecutionUnits` (10,000) | `Call`/`Eval` → `ErrExecutionLimitExceeded` |
| `MaxMemoryBytes` | `DefaultMaxMemoryBytes` (128 KiB) | `Call`/`Eval` → `ErrMemoryLimitExceeded` |
| Value nesting depth | 32 (fixed, not configurable) | `Call`/`Eval` → `ErrNestingTooDeep` |
| Jump offset (per function) | 32,767 opcodes (fixed 16-bit signed offset) | `Compile` → compile error |

Every run reports what it spent, whether it succeeded or not:

```go
result, err := vm.Call(chunk, luascript.CallOptions{}, ctx)
log.Printf("units=%d bytes=%d", result.Usage.ExecutionUnits, result.Usage.MemoryBytes)
```

Host callbacks are part of the accounting. Work a script triggers in your Go
code is charged explicitly with `call.ChargeExecution` and `call.ChargeMemory`,
so an expensive host function cannot be used to escape the budget.

`Usage.ExecutionUnits` is deterministic within a given `luascript` version: the
same version, chunk, and inputs always produce identical unit counts. Across
releases, adding new globals or standard library members can shift unit counts
slightly (for example, due to environment setup and table hash-probe counts).

Execution units bound work, not time, so to bound a call by the clock pass
`CallOptions.Context`. Cancellation is terminal — `pcall` cannot swallow it —
and the error wraps both `ErrCanceled` and `context.Cause`, so a deadline is
distinguishable from an exhausted budget. A callback that blocks can see the
same context through `HostCall.Context` and honor it itself.

To find out *where* a budget went, set `CallOptions.Profile` and read
`EvalResult.Profile`: per-line execution units and allocated bytes, sorted
deterministically. Profiling does not change what is metered.

`vm.Reset(limits)` returns a VM to a clean state for the next script, which is
what makes a VM safe to pool. Runtime failures raised by Lua or by a host
callback arrive as `*luascript.RuntimeError`, with the Lua traceback attached.

### Unchecked bytecode

`VMOptions.UncheckedBytecode` defaults to `false` as defense-in-depth for
untrusted scripts: every register, opcode, and constant access is bounds-checked
at runtime.

Embedders running compiler-produced chunks can opt in with
`UncheckedBytecode: true` for additional throughput on register- and loop-heavy
workloads. Compiler-produced chunks pass the bytecode verifier at load time
(backed by fuzz testing in
[`internal/runtime/verify_fuzz_test.go`](internal/runtime/verify_fuzz_test.go)),
while serialized binary chunks loaded via `LoadChunk` or `LoadChunkWithOptions`
always execute bounds-checked regardless of `UncheckedBytecode`. See
[`benchmarks/BASELINE.md`](benchmarks/BASELINE.md) for both checked and
unchecked benchmark numbers.

## Per-frame execution

`StartCall` and `StartEval` run a chunk under the VM's limits and hand back a
`*luascript.Suspended` when the script hits its execution-unit budget without
finishing. `Resume` gives it another slice:

```go
limits := luascript.Limits{MaxExecutionUnits: 2_500}
vm, _ := luascript.NewVM(luascript.VMOptions{Limits: limits})

result, pending, err := vm.StartCall(chunk, luascript.CallOptions{}, mobView)
for pending != nil {
	// Next frame: give the script another slice and see if it finishes.
	result, done, err := pending.Resume(luascript.ResumeOptions{ExecutionUnits: 2_500})
	if err != nil {
		return err
	}
	if done {
		break
	}
}
// result.Usage.ExecutionUnits is the cumulative cost across every slice,
// and result holds exactly what an uninterrupted run would have returned.
```

A suspended call holds its VM until it finishes or you `Discard` it, so a pool
of VMs is what bounds how many scripts can be mid-think at once. `vm.Eval`,
`vm.Call`, and `vm.Reset` return `ErrVMSuspended` while a suspension is
outstanding.

[`examples/frameloop`](examples/frameloop) is a runnable 100-mob tick built this
way, where one behavior in ten is too expensive to decide in a single frame:

```sh
$ go run ./examples/frameloop
frame   completed  suspended  deferred  units       wall
    1          63          8        29  22083       555µs
    2           0          8        29  20002       237µs
    3          33          4         0  21452       357µs
    4           2          2         0  5207        36µs
    5           1          1         0  4260        28µs
    6           1          0         0  103         1µs

Mobs            100 (100 decided, 0 still thinking after 6 frames)
Spread          10 mobs needed more than one frame to decide
Total units     73107 across all mobs
Per-mob slice   2500 units per frame, enforced; nothing overran it
Worst frame     555µs of a 16.667ms budget (3.3%)
Decisions       advance=46, attack=39, retreat=5, reposition=10
Replay          identical (decision digest 6b02d38312d8b90b)
```

Every mob decided, nothing overran its slice, the expensive behaviors spread
across frames, and a second run of the same world produced byte-identical
decisions. Only the wall-clock column varies between machines: the unit counts
and the digest are identical on `darwin/arm64` and `linux/amd64`, so determinism
here means across machines, not just across runs.

## Host values

Go values cross into Lua through `luascript.Value` constructors, and tables come
in two kinds: `Table`/`List` may be mutated by the script, `FrozenTable`/
`FrozenList` raise a runtime error on any write. Mutations to a `Table`/`List`
are confined to that call and are never visible to the host — to get data back,
return a table from Lua or invoke a `Func` callback. Non-empty `FrozenTable`,
`FrozenList`, and `Func` values are cached per call so repeated reads of the
same `Value` (for example, through a lazy handle field in a loop) convert once
and compare equal (`==`) within that call, while mutable tables/lists and empty
frozen tables stay distinct and no state persists across calls.

| Constructor | Lua value |
|---|---|
| `Nil()`, `Bool`, `Int`, `Float`, `String` | the matching primitive |
| `Table(map[string]Value)` / `FrozenTable(...)` | string-keyed table, mutable in-call (writes not visible to host) / read-only |
| `List([]Value)` / `FrozenList(...)` | 1-indexed sequence, mutable in-call (writes not visible to host) / read-only |
| `Func(name, HostFunc)` | callable that runs your Go code |
| `HandleType.New(value)` / `Handle(name, value, methods)` | opaque read-only host object with methods and optional lazy fields |

Returned values come back as `Value` and are read with `AsBool`, `AsInt`,
`AsFloat`, `AsString`, and `AsHandle`, dispatching on `Kind()`. `AsTable` and
`AsList` read detached tables and lists. Use `NewStrictVM` to reject unsupported
Lua values when returning from a script or passing arguments to a host callback.
`CallOptions.Globals`
injects extra values into the fresh per-call `_ENV` when a script expects
globals rather than arguments.

### Handles and lazy fields

When a script reads only a few fields out of a large host struct (such as an
entity or per-tick context), wrapping it in a `HandleType` avoids eagerly
marshaling every field into a `FrozenTable` on every call:

```go
entityType, err := luascript.NewHandleType("Entity", luascript.HandleTypeOptions{
	Methods: map[string]luascript.HostFunc{
		"damage": func(call *luascript.HostCall) ([]luascript.Value, error) {
			entity := call.Receiver().(*Entity)
			amount, err := call.ArgInt(1)
			if err != nil {
				return nil, err
			}
			entity.HP -= amount
			return []luascript.Value{luascript.Int(entity.HP)}, nil
		},
	},
	Index: func(call *luascript.HostCall, field string) (luascript.Value, error) {
		entity := call.Receiver().(*Entity)
		switch field {
		case "x":
			return luascript.Int(entity.X), nil
		case "hp":
			return luascript.Int(entity.HP), nil
		default:
			return luascript.Nil(), nil
		}
	},
})
```

- **Method precedence:** If `Methods` is set alongside `Index` or `IndexInt`,
  `Methods` win so a field cannot shadow a method of the same name. When both
  `Index` and `IndexInt` are omitted, `__index` points directly at the frozen
  method table with no Go callback indirection.
- **Quota accounting and safety:** Every `Index`, `IndexInt`, `Len`, and
  `Iterate` step is charged execution units like a `HostFunc`, propagates Go
  errors and quota limits, returns `nil` for unhandled key types, and rejects
  writes (`__newindex` is read-only).
- **Identity and type checks:** Two handles for the same Go value compare equal
  in Lua and hash consistently, using the deterministic object-ID scheme rather
  than pointer addresses. Read one back with `Value.AsHandle`, and type-check one
  inside a method with `HostCall.ArgHandle`.
- **Collection handles:** Set `IndexInt` for integer indexing (`h[1]` and
  `ipairs(h)`), `Len` for `#h` (omitted when unset so `#h` still errors), and
  `Iterate` for `pairs(h)`. `Iterate` callbacks must yield keys in a
  deterministic order (such as sorted map keys) to preserve replay determinism.

## CLI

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
version 1 [host profiles and document contexts](#host-profiles-and-document-contexts),
and `--default-profile` prints the profile analysis uses when a host supplies
none. The six `describe` output modes are mutually exclusive. `lsp` runs the
[language server](#language-server) over stdin and stdout. `complete`, `hover`,
`signature-help`, `diagnose`, `code-actions`, `semantic-tokens`,
`document-symbols`, `definition`, `references`, `highlight`, `prepare-rename`, `rename`,
`symbol-references`, `symbol-at-position`, `prepare-call-hierarchy`, `incoming-calls`, `outgoing-calls`,
`folding-ranges`, `selection-ranges`, `inlay-hints`, `format`, `format-range`,
`format-ranges`, and `format-on-type` are the
[headless queries](#headless-queries), which print
what the language server would answer for one source text. A script file with
one of those names runs with `luascript run <name>`.

Pass a source path, `-` for stdin, or `-e <source>` to `check`, `run`, or `test`.
Quote inline source with the shell's usual quoting rules.

| Flag | Applies to | Purpose |
|---|---|---|
| `-e <source>` | `check`, `run`, `test` | Use a Lua source string |
| `-max-source-bytes` | `check`, `run`, `test` | Source size limit in bytes |
| `-reserved-global` | `check`, `run`, `test` | Treat Lua 5.5 `global` as a reserved keyword |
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

### JSON reports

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

### Testing embedded scripts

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

## Host profiles and document contexts

`pkg/analysis` holds the contracts that editor tooling analyzes a script
against. It never executes Lua and never changes what the runtime provides.
The contract is specified in
[docs/design/language-server.md](docs/design/language-server.md).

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

profile.Sandbox().Globals() // the live sandbox without the profile's exclusions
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
provide them. Hosts enforce their own runtime restrictions.

The JSON Schemas live in [pkg/analysis/schemas](pkg/analysis/schemas) and are
printed by `luascript describe --profile-schema` and `--context-schema`. They
describe shape; rules that depend on other declarations or on the live sandbox
are enforced by the Go validator alone. A standalone example profile and
context are in [pkg/analysis/examples](pkg/analysis/examples).

### Conditional declarations and module entries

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
[example profile](pkg/analysis/testdata/profile/valid/entry-variants.json)
gives `on_used` two parameters for object and shared scripts, one for item
scripts, and forbids player mutations only for shared scripts. Each variant
has its own gate, parameters, results, `required` flag and `forbid_effects`.
A name can appear in either `entries` or `entry_variants`. The validator
rejects overlapping variants and limits each name in `entry_variants` to
64 condition maps across all its variants. If none matches, the editor
omits the hook from completions and reports a definition as unavailable
without assuming a signature or policy.

### Describing a returned function

For a script called through `VM.Call` or `VM.Call1`, set `chunk.returns` to
`"function"` and describe the single `chunk.entry`. The
[example profile](pkg/analysis/examples/function-profile.json) declares
`Context.tick`, an empty `Args` type and a string result. The
[document context](pkg/analysis/examples/function-context.json) adds
`Args.threshold` for this script. The [Go example](pkg/analysis/example_function_test.go)
builds both declarations in memory.

Run the example from the repository root. An empty array means the script
passed analysis.

```sh
go run ./cmd/luascript diagnose \
  --profile pkg/analysis/examples/function-profile.json \
  --context pkg/analysis/examples/function-context.json \
  pkg/analysis/examples/function.lua
```

The [script](pkg/analysis/examples/function.lua) returns a local function
named `act`. Returning a function literal works too. Both receive the declared
types by position, so authors can choose parameter names and omit unused
trailing parameters. The entry can specify `forbid_effects`, including effects
reached through helpers. For a returned table use `"module"` and named
`entries`. Omit `chunk` to impose no entry contract.

### Checking document keys and values

A profile can describe calls such as `world.state.get("steps")` even when each
document has different keys. The [example profile](pkg/headless/parity/fixtures/v1/typed-state/profile.json)
declares a closed key set called `private`. Both `get` and `set` take a
parameter named `key` with type `{"key":"private"}`. The [document context](pkg/headless/parity/fixtures/v1/typed-state/context.json)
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

The [Lua source](pkg/headless/parity/fixtures/v1/typed-state/source.lua)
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

### Converting an existing `HostSurface`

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
path into the surface. [docs/host-surface-conversion.md](docs/host-surface-conversion.md)
has the mapping table, the rejected forms, and when to author a profile
directly instead. `HostSurface`, `RenderDefinitions`, and the CLI are unchanged.

### Semantic view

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

### Diagnostics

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

### Completion, hover, and signature help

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

### Semantic tokens, outlines, and navigation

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

## Language server

[Set up LuaScript in VS Code](docs/vscode.md) to get completions, diagnostics,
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
  for incomplete source. [docs/formatting.md](docs/formatting.md) documents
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

### Contributors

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

[`examples/lspcontributor`](examples/lspcontributor) is a complete host server
built from the public packages alone.

`pkg/lsp/lsptest` drives a server from a test: a `Client` over any pair of
streams, `Start` for an in-memory session, and `Transcript` with `ReadMessages`
for one-shot runs of a binary.

### Quick fixes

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

#### Code action documentation

A Go host can register [LSP 3.18 code action documentation](https://microsoft.github.io/language-server-protocol/specifications/lsp/3.18/specification/#codeActionOptions)
with `lsp.Options.CodeActionDocumentation`. Each
entry pairs a unique action kind with an `lsp.Command` whose title is displayed
in the editor. The host's editor implements that command to show the help.
LuaScript advertises the entries in `codeActionProvider.documentation` when
the client announces `textDocument.codeAction.documentationSupport` during
initialization. Without entries or client support, the provider remains
`true`. Help commands appear only in the initialize result.

The [example host](examples/lspcontributor/main.go) registers `quickfix` help
with the command `questscript.showHelp`. Its editor can display the supplied
text argument in a help panel. The text explains when LuaScript can replace
a typo or insert a missing hook and why both repairs need a diagnostic that
still matches the current document.

## Headless queries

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
cursor at the offset: the [quick fixes](#quick-fixes) for the diagnostics the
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
[fixed style](docs/formatting.md), `[]` when nothing changes or the source is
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

### Golden fixtures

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
[`pkg/headless/parity/fixtures/v1`](pkg/headless/parity/fixtures/v1/README.md),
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

## Lua surface

Core Lua 5.5, plus pure, frozen subsets of `base`, `coroutine`, `math`, `table`,
`string`, and `utf8`.

Deliberately absent, because each one breaks sandboxing, determinism, or the
pure-Go build:

- `io`, `os`, and `debug`
- dynamic Go plugin compilation (`golib`)
- source and bytecode loading (`load`, `loadfile`, `dofile`, `string.dump`,
  `string.pack`/`unpack`/`packsize`)
- `print` and `warn` — return values, or call a host-provided logging callback
  instead
- `%p` pointer formatting and `collectgarbage`

`require` is available only when the host supplies one: set
`VMOptions.ModuleLoader` and the sandbox resolves module names through it,
never through a filesystem. Resolved modules are cached per call, so one call's
mutations never reach the next.

If you want a full-featured standalone Lua 5.5 interpreter in Go, use
[arnodel/golua](https://github.com/arnodel/golua) directly. `luascript` is for
the case where the script is input, not code you wrote.

## Conformance

[`conformance/`](conformance/) runs the **official Lua 5.5.0 test suite**, copied
verbatim, against the embedding API, and
[`conformance/CONFORMANCE.md`](conformance/CONFORMANCE.md) records what it
establishes:

- **11,924 of the suite's own assertions execute and pass.** The suite states
  nearly every expectation as an `assert`, so this is a count of its checks that
  ran and held. A test fails if the number drops.
- **Every standard library member the suite references is present**, except five
  omitted on purpose (`string.pack`/`unpack`/`packsize`/`dump` and `table.maxn`)
  — 69 referenced, 64 present. Lua 5.5 additions such as `table.create` are
  included, and a test fails if an omission quietly returns.
- **Nothing in the suite disagrees with reference Lua about behavior.** Every
  file that stops, stops on a feature the sandbox omits by design.

The suite cannot run to completion here, and never will: eleven files need
`load`, which the sandbox cannot provide even as a host function. So this is not
a pass-rate claim, and `CONFORMANCE.md` states where each of the 34 files stops
and why, hand-verified, pinned by a test that fails in both directions.

## Performance

Measured with [`benchmarks/`](benchmarks/), recorded in
[`benchmarks/BASELINE.md`](benchmarks/BASELINE.md), against every other Lua
implementation for Go. Against `gopher-lua`, the most widely used of them:

| Script | `luascript` | `gopher-lua` | |
|---|---:|---:|---|
| integer loop | 165,767 ns | 292,099 ns | **1.8× faster**, 110× fewer allocations |
| 20k tables | 4,797,285 ns | 12,423,386 ns | **2.6× faster**, 5.6× fewer allocations |
| format/concat/pattern scan | 2,927,475 ns | 6,885,377 ns | **2.4× faster**, 2.3× fewer allocations |
| recursive calls | 3,067,900 ns | 3,002,696 ns | 2% slower |

Medians of five runs of every engine at the same commit, on an idle
AMD Ryzen 7 PRO 8845HS.

`lunar` and `glua` are faster than `luascript` on call-heavy code — see
`BASELINE.md` for the full table, including what `VMOptions.UncheckedBytecode`
buys. For the workload this library is built for, the absolute numbers matter
more than the ratios: a 100-mob behavior tick costs **0.26 ms**, or 1.6% of a
60 Hz frame.

For focused Go benchmarks, profiling commands, and before-and-after comparisons,
see [Tracking performance](benchmarks/HOTSPOTS.md).

## Project layout

```text
benchmarks/         Cross-engine benchmarks and the recorded baseline
cmd/luascript/      CLI runner for local testing and diagnostics
conformance/        The official Lua 5.5.0 test suite and what it establishes
examples/frameloop/ 100-mob tick with per-frame budgets and resumption
examples/lspcontributor/ Host language server with a Go contributor
pkg/luascript/      Public embedding API (Compile, Chunk, VM, Limits, Value, HostFunc)
pkg/analysis/       Host profiles, document contexts, the sandbox catalog, syntax snapshots, and the semantic view for editor tooling
pkg/lsp/            Language server over streams, and its test client in lsptest
pkg/headless/       The editor queries without a server, and their golden fixtures and parity runner in parity
internal/compiler/  Lua 5.5 lexer, parser, AST, IR, optimizer, and bytecode compiler
internal/runtime/   Deterministic, quota-enforced Lua 5.5 VM runtime
internal/stdlib/    Frozen pure standard library subsets (base, coroutine, math, table, string, utf8)
internal/vm/        Pooled VM harness and panic/quota translation
```

## Development

Requires Go 1.27+, [Task](https://taskfile.dev/), and
[golangci-lint](https://golangci-lint.run/) v2.16+.

```sh
task ci          # Format check, vet, lint, race tests, and CGO_ENABLED=0 build
task format      # Format Go code and tidy go.mod
task lint        # Run golangci-lint
task test        # Run unit tests
task test:race   # Run unit tests with the race detector
task bench       # Run benchmarks, including the 100-mob tick benchmark
task build       # Build all packages with CGO_ENABLED=0
task verify:release  # Cross-build the release targets, inspect linkage, smoke test the native binary
task bench:latency   # Language server p50/p95 latency on the 16 KiB corpus
task fuzz            # Run every editor fuzz target for FUZZTIME each
```

[Release verification](docs/release-verification.md) describes what these
prove about a release, the results recorded so far, and what is still to be
measured on other hardware.

Releases are cut by running the **Release** workflow from the Actions tab. It
asks for a `patch`, `minor`, or `major` increment, derives the next version from
the latest published release, tags the current `main` commit, and publishes the
binaries, checksums, and Homebrew cask through
[GoReleaser](https://goreleaser.com/).

## Attribution and license

Licensed under the [Apache License, Version 2.0](LICENSE).

`luascript` is derived from
[github.com/arnodel/golua](https://github.com/arnodel/golua) by Arnaud
Delobelle (Apache-2.0). See [NOTICE](NOTICE) for attribution and modification
details.
