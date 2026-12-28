# CLI and fixtures

## Choose the command

Use the `luascript` binary deployed with the target version. From a luascript checkout, you can substitute `go run ./cmd/luascript` for local development. Build a binary with `go build -o /path/to/luascript ./cmd/luascript` if automation needs the CLI's exact exit status.

```sh
luascript describe --json
luascript check --json script.lua
luascript diagnose script.lua
luascript run --json -e 'return 1 + 2'
luascript test --json --cases cases.json script.lua
```

If needed, install a released CLI with `brew install --cask cafecito-games/tap/luascript` or `go install github.com/cafecito-games/luascript/cmd/luascript@latest`. Pin the Go module version in place of `latest` when matching a specific release.

| Command | Use |
| --- | --- |
| `describe` | Discover built-ins, available library members, and compiler and quota defaults. |
| `check` | Compile source under the same compiler options and source limit as the host. |
| `diagnose` | Find unknown names statically, and check the script against a host profile given with `--profile` and `--context`. Without a profile, names the host injects as globals are reported as unknown, and so is `require` unless the profile enables it. |
| `run` | Evaluate a standalone chunk for its return values. Use `test` when the chunk returns an entry function. |
| `test` | Compile once and call the returned function for each fixture with a fresh environment and budget. |

Pass a file, `-` for stdin, or `-e '…'` to `check`, `run`, or `test`. `test --cases -` reads fixtures from stdin when the source comes from a file or `-e`. Match the host with `--max-source-bytes` and `--reserved-global` as applicable. `run` and `test` also accept `--max-execution-units` and `--max-memory-bytes`, `--seed` for `math.random`, and `--profile`, a flag without a value that attributes units and bytes to source lines. `run` accepts `--strict` to enforce strict value marshaling. For a host that enables `require`, pass `--module-root <directory>` to `check`, `run`, or `test`; `require("a.b")` then loads `a/b.lua` under that directory.

## Diagnose scripts that use `require`

`diagnose` reports `require` as an unknown global unless the profile enables it. If the host sets a module loader, add `sandbox.modules` to its profile, or save this as `profile.json` when there is none, and run `luascript diagnose --profile profile.json script.lua`. Do not enable it for a host without a loader, where `require` is `nil`.

```json
{
  "schema_version": 1,
  "sandbox": {"modules": true}
}
```

`sandbox.modules` needs luascript v0.11.0 or later. If the binary rejects it as an unknown field, or the host's `require` has a different signature, leave it out and declare the global instead. A profile cannot do both.

```json
{
  "schema_version": 1,
  "globals": {
    "require": {"type": {"function": {
      "params": [{"name": "name", "type": "string"}],
      "returns": [{"dynamic": true}]
    }}}
  }
}
```

Members of the returned module are not checked, so cover them with `luascript test --module-root <directory>`.

## Test a host callback

Save as `restock.lua`.

```lua
return function(ctx, config)
    if ctx.stock >= config.minimum then
        return "skip"
    end

    local quantity = config.minimum - ctx.stock
    if ctx.queue_restock(ctx.item_id, quantity) then
        return "queued"
    end
    return "rejected"
end
```

Save as `cases.json` and run `luascript test --json --cases cases.json restock.lua`.

```json
{
  "cases": [
    {
      "name": "queues the missing quantity",
      "args": [{"stock": 2, "item_id": "flour", "queue_restock": {"$mock": "restock"}}, {"minimum": 5}],
      "calls": [{"mock": "restock", "args": ["flour", 3], "returns": [true], "execution_units": 25}],
      "returns": ["queued"]
    },
    {
      "name": "stock at the threshold skips the callback",
      "args": [{"stock": 5, "item_id": "flour", "queue_restock": {"$mock": "restock"}}, {"minimum": 5}],
      "returns": ["skip"]
    },
    {
      "name": "host rejects the request",
      "args": [{"stock": 2, "item_id": "flour", "queue_restock": {"$mock": "restock"}}, {"minimum": 5}],
      "calls": [{"mock": "restock", "args": ["flour", 3], "returns": [false]}],
      "returns": ["rejected"]
    }
  ]
}
```

- Give each case a unique non-blank `name` and exactly one of `returns` or `error`. Use `returns: []` to expect zero results and `returns: [null]` to expect one `nil`. For a quota failure, use `error: "execution_limit_exceeded"` or `error: "memory_limit_exceeded"` and set the relevant case `limits.execution_units` or `limits.memory_bytes` as needed. Unknown keys are rejected — the file accepts only `cases[]` with `name`, `args`, `globals`, `limits`, `seed`, `calls`, `returns`, and `error`; there is no comment field. The file must contain exactly one JSON document, at least one case, unique non-blank `name`s, and at most 10 MiB. Every `calls[].mock` must name a `$mock` declared in that case's `args` or `globals`.
- `args` supplies positional values, and `globals` supplies an object of injected global values when the host uses them. JSON objects and arrays become frozen tables. Integer literals become Lua integers, while decimals and exponents become floats. In an object, a `null` value leaves that key absent. In an **input** array (`args`, `globals`), a `null` produces a hole, so the Lua table is sparse and `ipairs`/`#` will not see past it — prefer omitting the element. In an **expectation** array (`returns`, `calls[].args`), trailing `null`s are dropped and an interior `null` is rejected as `invalid_cases`.
- Declare mock functions in `args` or `globals` with `{"$mock": "name"}`. The `calls` array is ordered and checks each mock name and its arguments. A call can return values and charge `execution_units` or `memory_bytes`. Omitted mock argument and return arrays are empty. An unexpected, out-of-order, or missing call fails the case.

## Read a JSON report

- Exit codes are `0` for success, `1` for an operation or case failure, and `2` for invalid invocation. Check `ok` and `diagnostics[].code` in the report. Compile diagnostics include the location when available. Runtime diagnostics may include a Lua `traceback`.
- Inspect `usage.execution_units` and `usage.memory_bytes` against `limits`. For `test`, inspect `cases[]` entries (`name`, `ok`, `limits`, `usage`, and optionally `returns`, `error`, `diagnostics`) since each case runs independently; `error` holds the raised failure while `diagnostics` lists every reason the case failed.
- Reported `returns` are typed values. Lua integers carry decimal strings in the report and `nil` carries `null`. In fixture inputs and expectations, write ordinary JSON values such as `3`, `false`, and `null`.
