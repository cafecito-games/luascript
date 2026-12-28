---
name: luascript
description: Write, review, or test Lua 5.5 scripts for the cafecito-games/luascript runtime. Use for sandbox-compatible Lua, embedded callbacks and host values, quota-aware or resumable scripts, coroutines, or the luascript describe, check, diagnose, run, and test commands.
---

# Write Lua for luascript

## Start with the host contract

- Find an existing script or the host code that loads it. Match the argument order, field names, callback signatures, return types, and quotas. Treat host-provided capabilities as application-specific.
- For `VM.Eval`, return the result directly from the chunk. For `VM.Call`, return a function and put the host arguments on that function, such as `return function(ctx, config) ... end`. The host runs the chunk anew on every call, and initialization and invocation share one budget.
- Run `luascript describe --json` on the build that will execute the script. It lists built-in globals, library members, compiler defaults, and default limits. The host may inject additional globals, pass callbacks as arguments, or enable `require`. See [runtime compatibility](references/runtime.md) for sandbox restrictions and supported value shapes.

## Write idiomatic Lua

- Use `local` for variables and `local function` for helpers. Prefer explicit arguments and returns, with early returns for invalid input or inapplicable work. Keep top-level setup small.
- Use dense 1-indexed sequences with `for i = 1, #items` or `ipairs`. A `nil` assignment removes the key, `ipairs` stops at the first hole, and `#` on a sparse table is unsuitable for counting. Use string keys for named fields.
- Only `nil` and `false` are falsey. Test `value == nil` when `false` is a valid value. Use an explicit `if` when a branch can produce `false` or `nil`, since `a and b or c` then falls through to `c`.
- Copy a `for` loop's control variable to a local before changing it. Lua 5.5 makes it read-only, and assigning to it is a compile error.
- Match the return arity. A call in the final position of `return f()` or an argument list can expand to multiple values. Bind the result to a local or use `(f())` when you need exactly one value.
- Use `ctx.callback(x)` for a host function that expects `x`. Use `ctx:callback(x)` only when the contract includes a receiver, because `:` adds `ctx` as the first argument.
- Treat incoming tables as read-only unless the contract permits mutation. Build a new table for output. Sort a local list of keys or use an explicitly ordered sequence when iteration order affects decisions or returned values.
- Bound work and allocation by input size. Prefer a single pass and early exits where they fit. Use `table.concat` for text assembled from many pieces. Measure large valid inputs under the host's limits, including any work charged by callbacks.

## Verify with the matching runtime

1. Run `luascript check --json script.lua` to compile with the project compiler. It reports syntax errors but not misspelled names.
2. Run `luascript diagnose script.lua` to find unknown globals and members. If the host has a profile, pass it with `--profile` so that host names, argument types, and return types are checked too. The command exits `0` even with findings, so read the output: `[]` means none.
3. Run `luascript run --json script.lua` for a chunk that returns data. Use `luascript test --json --cases cases.json script.lua` for a chunk that returns a function. Put host inputs, mock callbacks, and expected outcomes in the fixtures.
4. Cover normal behavior, meaningful boundaries, and the largest relevant input. Inspect `usage` alongside the expected result, and keep the host's limits fixed while addressing excess work.

See [CLI and fixtures](references/tooling.md) for setup, flags, JSON diagnostics, and a runnable callback example. If only a different Lua executable is available, report that luascript compatibility and quota usage are unverified.
