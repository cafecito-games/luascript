# Embedding guide

[← README](../README.md)

Compiling and caching chunks, quotas, and passing host values to scripts.

- [Compiling and caching](#compiling-and-caching)
- [Quotas](#quotas)
- [Host values](#host-values)

## Compiling and caching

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
[`internal/runtime/verify_fuzz_test.go`](../internal/runtime/verify_fuzz_test.go)),
while serialized binary chunks loaded via `LoadChunk` or `LoadChunkWithOptions`
always execute bounds-checked regardless of `UncheckedBytecode`. See
[`benchmarks/BASELINE.md`](../benchmarks/BASELINE.md) for both checked and
unchecked benchmark numbers.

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
