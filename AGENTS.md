# Repository Guidelines

## Project Structure and Module Organization

- `pkg/luascript/` exposes the embedding API for compilation, VM execution, values, and quotas.
- `pkg/analysis/` holds the editor-facing contracts and read-only analysis views: host profiles, document contexts, their JSON Schemas, the sandbox catalog shared with `describe`, tolerant syntax snapshots, the semantic view built from them, the completion, hover, and signature help queries over that view, and the one fixed formatting style with the structural editing queries, which `docs/formatting.md` documents. It may import `pkg/luascript` and internal packages; `pkg/luascript` must not import it.
- `pkg/lsp/` serves `pkg/analysis` over LSP 3.17 on two streams, and `pkg/lsp/lsptest` drives a server from a test. The server stays offline: it must not import `os`, `net`, or `os/exec`, which `TestTheServerHasNoWayToReachFilesProcessesOrTheNetwork` enforces. Add a request by registering a `feature` in `pkg/lsp/feature.go`.
- `pkg/headless/` answers the editor queries for one source text without a server. `headless.Queries()` is the one list of them: add a query there and the CLI gains the subcommand. `pkg/headless/parity` holds the golden fixtures under `fixtures/v1` and replays them through the Go API, a command line, and a language server; regenerate expected results with `go test ./pkg/headless/parity -run TestPublishedFixturesAgreeAcrossInterfaces -update` and review the diff.
- `cmd/luascript/` contains the CLI for running Lua snippets and files locally, `luascript lsp`, which serves `pkg/lsp` on stdin and stdout, and the headless queries, one subcommand for each entry of `headless.Queries()`, such as `complete`, `diagnose`, `code-actions`, and `rename`.
- `internal/compiler/` coordinates compilation across packages such as `scanner`, `parsing`, `astcomp`, and `ircomp`. The interpreter lives in `internal/runtime/`, the VM harness in `internal/vm/`, and the sandboxed standard libraries in `internal/stdlib/`.
- Tests live alongside Go source in `*_test.go` files. Lua test snippets are typically embedded as Go strings.

## Build, Test, and Development Commands

Use Go 1.27 or later, Task, and golangci-lint v2.16 or later. Run these commands from the repository root.

- `task ci` runs formatting checks, vet, lint, race tests, and a CGO-disabled build.
- `task build` compiles all packages with `CGO_ENABLED=0`. Run a local snippet with `go run ./cmd/luascript -e 'return 1 + 2'`.
- `task test` runs the full test suite without caching. Use `task test:race` for race detection and `task bench` for benchmarks with allocation counts.
- `task format` formats Go files and tidies module dependencies. Use `task format:check` to check formatting and `task lint` to run the linter.

## Coding Style and Naming

Use tabs for Go indentation and follow standard Go naming. Use MixedCaps for identifiers and capitalize exported API names. The formatter applies simplified `gofmt` and `goimports`, with module-local imports grouped separately. Keep runtime code pure Go and dependency-free beyond the standard library. Preserve deterministic execution, quota accounting, and isolation between VM calls.

## Testing Guidelines

Use Go's `testing` package and existing Testify assertions. Name tests `Test<Behavior>`, benchmarks `Benchmark<Behavior>`, and fuzz targets `Fuzz<Behavior>`. Test public behavior through the embedding API and put internal regressions in the affected package. For VM changes, cover relevant quota, isolation, or replay behavior. CI runs race tests and has no coverage threshold.

## Authoring Lua

Use this repository's CLI to verify Lua targeting the sandbox. Run it from a checkout with `go run ./cmd/luascript` or use the installed `luascript` binary.

- `luascript describe --json` lists the globals, library members, dialect defaults, and quotas in the installed binary.
- `luascript check --json script.lua` validates source. Pass `-` to check a snippet from stdin.
- `luascript run --json script.lua` reports return values and resource usage.
- `luascript test script.lua --cases cases.json --json` verifies a chunk that returns a function against host inputs, mock calls, and expected results. See [Testing embedded scripts](docs/cli.md#testing-embedded-scripts) for the fixture format.

## Commits and Pull Requests

Use short, imperative commit subjects such as “Preserve VM limits after reset,” matching the existing history. In pull requests, explain the behavior change, link any related issue, and record the checks you ran.
