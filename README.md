<div align="center">

# luascript

**Lua 5.5 for untrusted game and application scripts — pure Go, deterministic, and bounded by quotas you set.**

[![PR Checks](https://github.com/cafecito-games/luascript/actions/workflows/pr-checks.yml/badge.svg?branch=main)](https://github.com/cafecito-games/luascript/actions/workflows/pr-checks.yml)
[![Release](https://github.com/cafecito-games/luascript/actions/workflows/release.yml/badge.svg)](https://github.com/cafecito-games/luascript/actions/workflows/release.yml)
[![Latest release](https://img.shields.io/github/v/release/cafecito-games/luascript?sort=semver&label=release)](https://github.com/cafecito-games/luascript/releases/latest)
[![Go Reference](https://pkg.go.dev/badge/github.com/cafecito-games/luascript.svg)](https://pkg.go.dev/github.com/cafecito-games/luascript/pkg/luascript)
[![Go version](https://img.shields.io/github/go-mod/go-version/cafecito-games/luascript)](go.mod)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)

[Install](#install) · [Agent skill](#agent-skill) · [Quick start](#quick-start) · [Quotas](#quotas) · [Host values](#host-values) · [CLI](#cli) · [Lua surface](#lua-surface)

</div>

---

`luascript` embeds Lua 5.5 in Go programs that have to run scripts they do not
trust: mod files, designer-authored AI behaviors, player-written automation,
rules shipped as content rather than code. It compiles once, runs many times in
pooled VMs, meters every execution against explicit limits, and produces the
same result on every machine and every run.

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
| Same input, same output? | pointer-dependent `tostring`, map iteration order, seeded RNG | deterministic: stable object IDs, sorted materialization, no RNG |
| Reach outside the sandbox | `io`, `os`, `require`, `debug`, bytecode loading | none of it is compiled in |
| Toolchain | CGO, a C compiler, a cross-compilation story | `CGO_ENABLED=0`, standard library only |
| Leftover state between runs | shared globals, mutated stdlib | fresh `_ENV` per call, frozen libraries |

Three properties carry the design:

- **Bounded.** Source size (`16 KiB`), metered execution units (`10,000`), and
  metered guest allocations (`128 KiB`) are enforced by default, and every one
  of them is yours to set. A script cannot spend more than you allow.
- **Deterministic.** No `//go:linkname` hooks, monotonic object IDs for
  reference hashing and `tostring()`, sorted map materialization across the
  Go/Lua boundary, no `crypto/rand` seeding, no GC-timed `__gc` callbacks. The
  same chunk and the same inputs replay identically.
- **Isolated.** Compile to an immutable `*luascript.Chunk` at load time, then
  execute it in pooled single-threaded VMs with a fresh `_ENV` and frozen
  standard libraries on every call. One script cannot leave anything behind for
  the next.

## Install

As a library:

```sh
go get github.com/cafecito-games/luascript
```

The CLI, for trying snippets and inspecting quota usage:

```sh
brew install cafecito-games/tap/luascript
```

```sh
go install github.com/cafecito-games/luascript/cmd/luascript@latest
```

Prebuilt macOS, Linux, and Windows binaries for `amd64` and `arm64` are
attached to every [release](https://github.com/cafecito-games/luascript/releases/latest).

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

Every run reports what it spent, whether it succeeded or not:

```go
result, err := vm.Call(chunk, luascript.CallOptions{}, ctx)
log.Printf("units=%d bytes=%d", result.Usage.ExecutionUnits, result.Usage.MemoryBytes)
```

Host callbacks are part of the accounting. Work a script triggers in your Go
code is charged explicitly with `call.ChargeExecution` and `call.ChargeMemory`,
so an expensive host function cannot be used to escape the budget.

`vm.Reset(limits)` returns a VM to a clean state for the next script, which is
what makes a VM safe to pool. Runtime failures raised by Lua or by a host
callback arrive as `*luascript.RuntimeError`, with the Lua traceback attached.

## Host values

Go values cross into Lua through `luascript.Value` constructors, and tables come
in two kinds: `Table`/`List` are writable by the script, `FrozenTable`/
`FrozenList` are not.

| Constructor | Lua value |
|---|---|
| `Nil()`, `Bool`, `Int`, `Float`, `String` | the matching primitive |
| `Table(map[string]Value)` / `FrozenTable(...)` | string-keyed table, writable / read-only |
| `List([]Value)` / `FrozenList(...)` | 1-indexed sequence, writable / read-only |
| `Func(name, HostFunc)` | callable that runs your Go code |

Returned values come back as `Value` and are read with `AsBool`, `AsInt`,
`AsFloat`, and `AsString`, dispatching on `Kind()`. `AsTable` and `AsList`
read detached tables and lists. Use `NewStrictVM` to reject unsupported Lua
values when returning from a script or passing arguments to a host callback.
`CallOptions.Globals`
injects extra values into the fresh per-call `_ENV` when a script expects
globals rather than arguments.

## CLI

```sh
luascript -e 'return 1 + 2'
luascript script.lua
luascript check --json script.lua
printf 'return 1 + 2\n' | luascript run --json -
luascript run --json --max-execution-units 500 -e 'while true do end'
luascript test script.lua --cases cases.json --json
luascript describe --json
luascript -version
```

`check` compiles source with the same compiler used by the embedding API.
`run` evaluates the chunk and returns its results. `test` compiles once and
calls the function returned by the chunk with a fresh environment and quota
budget per case. `describe` lists the installed binary's Lua version, globals,
library members, compiler defaults, and quota defaults.

Pass a source path, `-` for stdin, or `-e <source>` to `check`, `run`, or `test`.
Quote inline source with the shell's usual quoting rules.

| Flag | Purpose |
|---|---|
| `-e <source>` | Use a Lua source string |
| `-max-source-bytes` | Source size limit in bytes |
| `-max-execution-units` | Metered execution unit limit |
| `-max-memory-bytes` | Metered guest allocation limit in bytes |
| `-reserved-global` | Treat Lua 5.5 `global` as a reserved keyword |
| `--cases <file>` | Test fixtures as JSON. Use `-` to read fixtures from stdin when the Lua source comes from a file or `-e`. |
| `--json` | Write one JSON report to stdout |
| `-version` | Print version information and exit |

### JSON reports

`--json` writes one document on success or failure. The report contains
`schema_version` (currently `1`), `command`, and `ok`. Use the exit status for
success or failure (`0` for success, `1` for an operation failure, `2` for
invalid invocation) and `diagnostics[].code` for details. Compile diagnostics
include `file`, `line`, and `column` when available. Runtime diagnostics include a
Lua `traceback` when available. `run` reports `usage` and `limits` even when
execution fails. `test` reports those fields for each case.

Return values appear in order in `returns` with explicit `type` and `value`
fields. Lua `nil` uses JSON `null`, integers use decimal strings so all 64 bits
survive JSON parsing, and floats use JSON numbers or the strings `NaN`, `+Inf`,
and `-Inf`. Binary strings use `"encoding":"base64"`. Dense 1-indexed Lua
tables are lists. Empty tables and tables with UTF-8 string keys appear as
objects containing the raw entries. Functions, sparse or mixed-key tables,
non-UTF-8 table keys, and cyclic or shared tables produce
`unsupported_value` diagnostics.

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

Each case needs a unique `name` and either a `returns` array or an expected
`error` code such as `execution_limit_exceeded`. Optional `args` supplies
positional arguments, `globals` supplies fields for the call environment, and
`limits` can override `execution_units` and `memory_bytes`. JSON objects and
arrays become read-only Lua tables. Use JSON integer literals for Lua integers
and decimals or exponents for Lua floats. JSON `null` becomes Lua `nil`;
inside a table it leaves that key absent.

Declare mock functions in `args` or `globals` with `{"$mock":"name"}`.
`calls` lists the expected mock invocations in order. Each entry can assert
`args`, supply `returns`, and charge `execution_units` or `memory_bytes`.
Omitted arrays default to empty. Unexpected, out-of-order, or missing calls
fail the case. The command runs every case and exits nonzero if any fail.

## Lua surface

Core Lua 5.5, plus pure, frozen subsets of `base`, `math`, `table`, `string`,
and `utf8`.

Deliberately absent, because each one breaks sandboxing, determinism, or the
pure-Go build:

- `io`, `os`, `package`/`require`, and `debug`
- dynamic Go plugin compilation (`golib`)
- untrusted binary bytecode loading (`string.dump`, binary `load`)
- goroutine-backed coroutines, `math.random`, `%p` pointer formatting, and
  `collectgarbage`

If you want a full-featured standalone Lua 5.5 interpreter in Go, use
[arnodel/golua](https://github.com/arnodel/golua) directly. `luascript` is for
the case where the script is input, not code you wrote.

## Project layout

```text
cmd/luascript/      CLI runner for local testing and diagnostics
pkg/luascript/      Public embedding API (Compile, Chunk, VM, Limits, Value, HostFunc)
internal/compiler/  Lua 5.5 lexer, parser, AST, IR, optimizer, and bytecode compiler
internal/runtime/   Deterministic, quota-enforced Lua 5.5 VM runtime
internal/stdlib/    Frozen pure standard library subsets (base, math, table, string, utf8)
internal/vm/        Pooled VM harness and panic/quota translation
```

## Development

Requires Go 1.26+, [Task](https://taskfile.dev/), and
[golangci-lint](https://golangci-lint.run/) v2.

```sh
task ci          # Format check, vet, lint, race tests, and CGO_ENABLED=0 build
task format      # Format Go code and tidy go.mod
task lint        # Run golangci-lint
task test        # Run unit tests
task test:race   # Run unit tests with the race detector
task bench       # Run benchmarks, including the 100-mob tick benchmark
task build       # Build all packages with CGO_ENABLED=0
```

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
