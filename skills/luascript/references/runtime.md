# Runtime compatibility

## Language and libraries

`luascript` compiles Lua 5.5 source. Use ordinary Lua tables, lexical scoping and closures, numeric and generic loops, varargs, multiple returns, and integer and floating-point arithmetic. The compiler treats `global` as a contextual keyword by default. `--reserved-global` matches a host that enables `CompileOptions.ReservedGlobal`.

The sandbox exposes a subset of Lua's base functions and frozen `math`, `table`, `string`, and `utf8` tables. For example, `pairs`, `ipairs`, `type`, `tonumber`, `tostring`, `pcall`, `math.floor`, `table.sort`, `table.create`, `string.find`, and `utf8.len` are available. Use the target build's `luascript describe --json` for the full list under `capabilities.globals` and `capabilities.libraries`.

| Absent or restricted | Script approach |
| --- | --- |
| `io`, `os`, `package`, `require`, `debug`, `golib` | Keep helpers local and use explicit host inputs or callbacks for external capabilities. |
| `print`, `warn` | Return values for inspection or use a logging callback defined by the host. |
| `load`, `loadfile`, `dofile`, `string.dump`, `string.pack`, `string.unpack`, `string.packsize` | Ship Lua source to the host and pass structured values across the boundary. |
| `coroutine`, `collectgarbage`, GC-timed `__gc` callbacks | Keep work bounded within the current execution. Carry progress between executions as explicit host state. |
| `string.format` with `%p` | Use explicit IDs for ordering or identity across calls. `math.random` and `math.randomseed` are available and backed by a deterministic, host-seeded per-call xoshiro256** PRNG (`CallOptions.RandomSeed`, `--seed`, or fixture `seed`). |

`#text` counts bytes, and `string.sub` and `string.find` use byte positions. Use `utf8.len` or `utf8.codes` when the script needs code points. Lua patterns use `%` escapes. Use `string.find(text, needle, 1, true)` for literal user-supplied text.

## Values and isolation

- Each execution starts with a fresh `_ENV`. Globals, chunk locals, and closures created during a call are recreated on the next call. Use the host contract for persistent state. The same inputs and deterministic host callbacks allow repeatable execution. Keep business logic independent of a map's traversal order and put tie-breakers in sort comparators when needed.
- The Go host can inject values with `CallOptions.Globals` or pass positional values to `VM.Call`. `FrozenTable` and `FrozenList` are read-only: any write raises a runtime error. `Table` and `List` create guest tables the script may mutate, but those mutations are confined to that call and never reach the host. Fixture objects and arrays are always read-only.
- Use primitives and plain data tables at the host boundary. The CLI fixture runner, `run --strict`, and strict Go VMs enforce supported return shapes (`run --json` also rejects values that cannot be JSON-encoded). Use dense sequences or string-keyed records. Empty tables decode as records. Strict conversion rejects functions as data, sparse or mixed-key tables, and cyclic or shared table references. The CLI JSON encoder also requires UTF-8 table keys. Host callbacks themselves can be passed in from Go or declared as fixture mocks.

## Quotas and errors

The defaults are 16 KiB of Lua source, 10,000 metered execution units, and 128 KiB of metered guest allocations. Hosts may configure different limits. Tables crossing the host boundary may nest at most 32 levels; deeper values fail the call with `nesting_too_deep`. Work and allocation include argument materialization, chunk setup, Lua execution, and any quota charges made by the host callback. Execution and memory budgets start fresh on each invocation.

Use `pcall` or `xpcall` for recoverable Lua errors when the contract calls for it. Quota exhaustion terminates the execution and reaches the host as an error. Check usage under production-like limits, especially for loops over host data, string pattern matching, and callback work.
