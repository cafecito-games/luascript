<div align="center">

<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/luascript-logo-dark.svg">
    <img src="docs/assets/luascript-logo-light.svg" alt="luascript" width="440">
  </picture>
</h1>

**An embeddable Lua 5.5 library for Go.**<br>
Pure Go and sandboxed, with deterministic execution, configurable quotas,
resumable scripts, and built-in editor support.

[![PR Checks](https://github.com/cafecito-games/luascript/actions/workflows/pr-checks.yml/badge.svg?branch=main)](https://github.com/cafecito-games/luascript/actions/workflows/pr-checks.yml)
[![Release](https://github.com/cafecito-games/luascript/actions/workflows/release.yml/badge.svg)](https://github.com/cafecito-games/luascript/actions/workflows/release.yml)
[![Latest release](https://img.shields.io/github/v/release/cafecito-games/luascript?sort=semver&label=release)](https://github.com/cafecito-games/luascript/releases/latest)
[![Go Reference](https://pkg.go.dev/badge/github.com/cafecito-games/luascript.svg)](https://pkg.go.dev/github.com/cafecito-games/luascript/pkg/luascript)
[![Go version](https://img.shields.io/github/go-mod/go-version/cafecito-games/luascript)](go.mod)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)

[Install](#install) · [Quick start](#quick-start) · [Per-frame execution](#per-frame-execution) · [CLI](#cli) · [Editor support](#editor-support) · [Performance](#performance) · [Documentation](#documentation)

</div>

---

`luascript` adds Lua scripting to Go programs: game logic, mods, automation,
configurable rules, or anything else you would rather script than recompile.
Compile a script once, run it many times in pooled VMs, and get the same result
on every machine and every run.

- **Bounded.** Source size, execution and memory are metered against limits you
  declare. A script cannot spend more than you allow.
- **Deterministic.** The same chunk and inputs replay identically: stable object
  IDs, sorted map conversion and a random number generator seeded by the host.
- **Resumable.** A script that runs out of budget can pause and pick up on the
  next frame, returning exactly what an uninterrupted run would have. No other
  Lua implementation for Go offers this.
- **Isolated.** Every call gets fresh globals and frozen standard libraries, so
  one script leaves nothing behind for the next.

### Why not a general-purpose Lua binding?

| | Typical embedded Lua | `luascript` |
|---|---|---|
| **Runaway script** | Hangs the frame unless you wire a debug hook | Stops at a limit you declared |
| **Memory growth** | Bounded by the process | Metered per execution |
| **Same input, same output** | Varies with pointers, map order and the clock | Always |
| **Sandbox escape routes** | `io`, `os`, `debug`, filesystem `require`, bytecode loading | Not compiled in; `require` uses only a loader you supply |
| **State between runs** | Shared globals, mutated standard library | None |
| **Needs more than one frame** | Kill it or overrun | Suspend, then resume next frame |
| **Cost of host callbacks** | Unmetered | Charged to the script |
| **Toolchain** | CGO and a C compiler | `CGO_ENABLED=0`, standard library only |

## Install

**Go library**

```sh
go get github.com/cafecito-games/luascript
```

**CLI on macOS**, with [Homebrew](https://brew.sh/)

```sh
brew install --cask cafecito-games/tap/luascript
```

**CLI from source**, with Go 1.27 or later

```sh
go install github.com/cafecito-games/luascript/cmd/luascript@latest
```

Use `@main` instead of `@latest` for unreleased features.

Prebuilt binaries for Linux, macOS and Windows, on x86-64 and ARM64, are on the
[latest release](https://github.com/cafecito-games/luascript/releases/latest).

<details>
<summary><strong>Linux binary</strong></summary>

Download the archive ending in `linux_amd64.tar.gz` for x86-64 or
`linux_arm64.tar.gz` for ARM64. Run these commands in a directory containing
just that download.

```sh
mkdir -p "$HOME/.local/bin"
tar -xzf luascript_*_linux_*.tar.gz -C "$HOME/.local/bin" luascript
```

Make sure `$HOME/.local/bin` is on your `PATH`.

</details>

<details>
<summary><strong>Windows binary</strong></summary>

1. Download the archive ending in `windows_amd64.zip` for x64 or
   `windows_arm64.zip` for ARM64.
2. Extract `luascript.exe` into a folder such as `C:\Tools\LuaScript`.
3. Open **Edit environment variables for your account** from Start.
   Under **User variables**, select **Path → Edit → New** and add the folder
   containing `luascript.exe`. Restart any open terminals and editors.

</details>

<details>
<summary><strong><code>luascript</code> not found, or the wrong version, after <code>go install</code></strong></summary>

Put the directory printed by `go env GOBIN` on your `PATH` before any older
LuaScript installation. If the output is empty, use the `bin` directory
under the path printed by `go env GOPATH`. Restart your editor if it was open.

</details>

Run `luascript -version` in a new terminal to check the installation.

### Agent skill

If a coding agent writes your Lua, install the
[luascript skill](skills/luascript/SKILL.md) in that project. It covers
idiomatic Lua, the sandbox, and checking scripts with the CLI, which it needs
installed separately.

```sh
npx skills add cafecito-games/luascript --skill luascript
```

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

```text
status=running retreated=true cpu=47 mem=787
```

`Compile` runs once at load time, and the chunk it returns is immutable and
reusable. `vm.Call` invokes a chunk that returns a function; `vm.Eval` runs a
chunk for its own return values.

## Quotas

Start from `luascript.DefaultLimits()` and change what you need for each VM.

| Limit | Default | When a script exceeds it |
|---|---|---|
| `MaxSourceBytes` | 16 KiB | `ErrSourceTooLarge` |
| `MaxExecutionUnits` | 10,000 | `ErrExecutionLimitExceeded`, or suspend and resume |
| `MaxMemoryBytes` | 128 KiB | `ErrMemoryLimitExceeded` |

`result.Usage` reports what each run spent, whether or not it succeeded. Go
callbacks charge their own work with `call.ChargeExecution` and
`call.ChargeMemory`, so an expensive host function can't be used to escape the
budget. To bound a call by the clock as well, pass `CallOptions.Context`.

The [embedding guide](docs/embedding.md#quotas) covers the fixed limits,
cancellation, per-line profiling and pooling VMs.

## Per-frame execution

`StartCall` hands back a `*luascript.Suspended` when a script uses up its
execution units without finishing. `Resume` gives it another slice:

```go
limits := luascript.DefaultLimits()
limits.MaxExecutionUnits = 2_500
vm, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
if err != nil {
	return err
}

result, pending, err := vm.StartCall(chunk, luascript.CallOptions{}, mobView)
for err == nil && pending != nil {
	// Next frame: give the script another slice and see if it finishes.
	var done bool
	result, done, err = pending.Resume(luascript.ResumeOptions{ExecutionUnits: 2_500})
	if done {
		break
	}
}
if err != nil {
	return err
}
// result holds exactly what an uninterrupted run would have returned, and
// result.Usage.ExecutionUnits is the cumulative cost across every slice.
```

A suspended call holds its VM until it finishes or you `Discard` it, so the size
of your VM pool bounds how many scripts can be mid-think at once. Until then,
`vm.Eval`, `vm.Call` and `vm.Reset` return `ErrVMSuspended`. `StartEval` does the
same for `Eval`. A host callback that genuinely waits can refresh the budget with
`HostCall.Renew`.

A script can't pause inside a `table.sort` comparator, a `string.gsub` callback
or a metamethod, so running out of budget there can end the call with
`ErrExecutionLimitExceeded`. Memory is counted across all slices.

[`examples/frameloop`](examples/frameloop) runs a 100-mob tick this way, where
one behavior in ten is too expensive to decide in a single frame:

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

Pass Go data and functions into Lua with `luascript.Value` constructors:

| Constructor | In Lua |
|---|---|
| `Nil`, `Bool`, `Int`, `Float`, `String` | The matching primitive |
| `Table`, `List` | A table the script can change, without affecting the host |
| `FrozenTable`, `FrozenList` | A read-only table |
| `Func` | A function that runs your Go code |
| `HandleType.New`, `Handle` | An opaque host object with methods and optional lazy fields |

Read results back with `AsBool`, `AsInt`, `AsFloat`, `AsString`, `AsTable`,
`AsList` and `AsHandle`. For large structs, a
[handle with lazy fields](docs/embedding.md#handles-and-lazy-fields) converts
only the fields a script reads.

## CLI

| Command | What it does |
|---|---|
| `luascript script.lua` | Run a script (`-e` runs a string) |
| `luascript check script.lua` | Compile without running |
| `luascript run --json script.lua` | Run and report return values, usage and limits |
| `luascript test script.lua --cases cases.json` | Test a script against inputs, mock calls and expected results |
| `luascript describe` | List the sandbox's globals, libraries and defaults, or generate editor definitions |
| `luascript lsp` | Start the language server |

```sh
luascript -e 'return 1 + 2'
luascript run --json --max-execution-units 500 -e 'while true do end'
```

Add `--json` to `check`, `run`, `test` or `describe` for machine-readable output.
The [CLI reference](docs/cli.md) has every flag, the report format and the
[test case format](docs/cli.md#testing-embedded-scripts).

## Editor support

`luascript lsp` gives any LSP editor completion, hover, diagnostics, quick fixes,
navigation, rename and formatting. It works offline and never runs your script.
[Set it up in VS Code](docs/vscode.md).

Describe your own API in a [host profile](docs/analysis.md) and the editor checks
scripts against it too:

```sh
luascript lsp --profile profile.json
```

You can also embed the [language server](docs/language-server.md) in a Go host
and add your own rules, or run the same checks from a script or CI as
[headless queries](docs/headless-queries.md).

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
[arnodel/golua](https://github.com/arnodel/golua) directly. `luascript` is
built for embedding, so it leaves those features out.

## Conformance

The [official Lua 5.5.0 test suite](conformance/), copied verbatim, runs against
the embedding API:

- **11,924 of the suite's own assertions execute and pass**, and a test fails if
  that number drops.
- **64 of the 69 standard library members the suite references are present.** The
  other five (`string.pack`/`unpack`/`packsize`/`dump` and `table.maxn`) are
  omitted on purpose.
- **Nothing in the suite disagrees with reference Lua about behavior.** Every
  file that stops, stops on a feature the sandbox omits by design.

This is not a pass-rate claim: the suite can't run to completion here, because
eleven files need `load`. [`CONFORMANCE.md`](conformance/CONFORMANCE.md) states
where each of the 34 files stops and why.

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

## Documentation

| Guide | What's in it |
|---|---|
| [Embedding](docs/embedding.md) | Chunk caching, quotas, host values and handles |
| [CLI](docs/cli.md) | Flags, JSON reports and script test cases |
| [VS Code](docs/vscode.md) | Editor setup |
| [Host profiles and analysis](docs/analysis.md) | Describing your API, diagnostics and the Go analysis package |
| [Language server](docs/language-server.md) | Protocol behavior, limits, contributors and quick fixes |
| [Headless queries](docs/headless-queries.md) | Editor queries without a server, and golden fixtures |
| [Formatting](docs/formatting.md) | The one fixed style and its rules |
| [Converting a `HostSurface`](docs/host-surface-conversion.md) | Moving existing definitions to a profile |
| [Go API reference](https://pkg.go.dev/github.com/cafecito-games/luascript/pkg/luascript) | Every exported type and function |

## Development

Requires Go 1.27+, [Task](https://taskfile.dev/), and
[golangci-lint](https://golangci-lint.run/) v2.16+.

```sh
task ci              # Format check, vet, lint, race tests, and CGO_ENABLED=0 build
task format          # Format Go code and tidy go.mod
task lint            # Run golangci-lint
task test            # Run unit tests
task test:race       # Run unit tests with the race detector
task bench           # Run benchmarks, including the 100-mob tick benchmark
task build           # Build all packages with CGO_ENABLED=0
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

<details>
<summary><strong>Project layout</strong></summary>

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

</details>

## Attribution and license

Licensed under the [Apache License, Version 2.0](LICENSE).

`luascript` is derived from
[github.com/arnodel/golua](https://github.com/arnodel/golua) by Arnaud
Delobelle (Apache-2.0). See [NOTICE](NOTICE) for attribution and modification
details.
