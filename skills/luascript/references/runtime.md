# Runtime compatibility

## Language and libraries

`luascript` compiles Lua 5.5 source. Use ordinary Lua tables, lexical scoping and closures, numeric and generic loops, varargs, multiple returns, and integer and floating-point arithmetic. The compiler treats `global` as a contextual keyword by default. `--reserved-global` matches a host that enables `CompileOptions.ReservedGlobal`.

The sandbox exposes a subset of Lua's base functions and frozen `coroutine`, `math`, `table`, `string`, and `utf8` tables. For example, `pairs`, `ipairs`, `type`, `tonumber`, `tostring`, `pcall`, `math.floor`, `table.sort`, `table.create`, `string.find`, and `utf8.len` are available. Use the target build's `luascript describe --json` for the full list under `capabilities.globals` and `capabilities.libraries`.

| Absent or restricted | Script approach |
| --- | --- |
| `io`, `os`, `package`, `debug`, `golib` | Use explicit host inputs or callbacks for external capabilities. |
| `require` | Available only when the host sets `VMOptions.ModuleLoader`, or the CLI gets `--module-root`. Otherwise keep helpers local to the script. Modules are cached for one call, so their state does not persist. |
| `print`, `warn` | Return values for inspection or use a logging callback defined by the host. |
| `load`, `loadfile`, `dofile`, `string.dump`, `string.pack`, `string.unpack`, `string.packsize` | Ship Lua source to the host and pass structured values across the boundary. |
| `collectgarbage`, GC-timed `__gc` callbacks | Use `local value <close>` with a `__close` metamethod for cleanup at the end of a scope. |
| `string.format` with `%p` | Use explicit IDs for ordering or identity across calls. |

`math.random` and `math.randomseed` are available. They use a deterministic generator that the host seeds for each call with `CallOptions.RandomSeed`, `--seed`, or a fixture's `seed`.

`#text` counts bytes, and `string.sub` and `string.find` use byte positions. Use `utf8.len` or `utf8.codes` when the script needs code points. Lua patterns use `%` escapes. Use `string.find(text, needle, 1, true)` for literal user-supplied text.

## Coroutines

`coroutine` is available for generators and staged work inside one call. A coroutine shares the call's budget, cannot outlive the call, and cannot be returned to the host. Yielding at the top level of a script is an error.

A coroutine can yield through `pcall`. It cannot yield from inside a `table.sort` comparator, a `string.gsub` replacement function, or a metamethod: that fails with `attempt to yield across a Go-call boundary`.

## Values and isolation

- Each execution starts with a fresh `_ENV`. Globals, chunk locals, and closures created during a call are recreated on the next call. Use the host contract for persistent state. The same inputs and deterministic host callbacks allow repeatable execution. Keep business logic independent of a map's traversal order and put tie-breakers in sort comparators when needed.
- The Go host can inject values with `CallOptions.Globals` or pass positional values to `VM.Call`. `FrozenTable` and `FrozenList` are read-only: any write raises a runtime error. `Table` and `List` create guest tables the script may mutate, but those mutations are confined to that call and never reach the host. Fixture objects and arrays are always read-only.
- Use primitives and plain data tables at the host boundary. The CLI fixture runner, `run --strict`, and strict Go VMs enforce supported return shapes (`run --json` also rejects values that cannot be JSON-encoded). Use dense sequences or string-keyed records. Empty tables decode as records. Strict conversion rejects functions as data, sparse or mixed-key tables, and cyclic or shared table references. The CLI JSON encoder also requires UTF-8 table keys. Host callbacks themselves can be passed in from Go or declared as fixture mocks.

## Quotas and errors

The defaults are 16 KiB of Lua source, 10,000 metered execution units, and 128 KiB of metered guest allocations. Hosts may configure different limits. Tables crossing the host boundary may nest at most 32 levels; deeper values fail the call with `nesting_too_deep`. Work and allocation include argument materialization, chunk setup, Lua execution, and any quota charges made by the host callback. Execution and memory budgets start fresh on each invocation, and a host callback can renew both after a genuine wait.

Use `pcall` or `xpcall` for recoverable Lua errors when the contract calls for it. They cannot catch quota exhaustion, which ends the execution and reaches the host as an error unless the host runs the script in resumable mode. Check usage under production-like limits, especially for loops over host data, string pattern matching, and callback work.

## Resumable hosts

A host that uses `VM.StartCall` or `VM.StartEval` can pause a script when its execution units run out and continue it later, often on the next frame. The script needs no changes: locals, coroutines, and `pcall` frames survive the pause, and the result matches an uninterrupted run.

- Keep heavy work out of `table.sort` comparators, `string.gsub` replacement functions, and metamethods. A script cannot pause inside them, so exhausting the budget there can fail the call. Compute sort keys in an ordinary loop first.
- Memory is counted across all slices. Resuming does not refill it, so a long script still has to fit the host's memory limit.
- The CLI does not run in resumable mode. `run` and `test` report `execution_limit_exceeded` where such a host would pause, so raise `--max-execution-units` to measure the total cost.
