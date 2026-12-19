# Tracking performance

Run from the repository root on an idle machine. Keep the Go version and CPU settings fixed. Run this once before editing, then repeat with `after.txt` as the output file.

```sh
bench='^Benchmark(TickContext|StringPipeline|100ScriptedMobsTick)$'
go test ./pkg/luascript -run '^$' -bench "$bench" -cpu=1 -benchmem \
  -benchtime=300ms -count=10 > before.txt
```

Compare with `benchstat before.txt after.txt` (from `golang.org/x/perf/cmd/benchstat`). For small differences, increase the duration on both runs. Check the 100-mob tick alongside individual context changes to see how much they help a complete frame.

## Baseline

Medians from the command above with runtime code at `a4b5c53`, Go 1.26.9, linux/amd64, AMD Ryzen 7 PRO 8845HS. These are local reference measurements.

| Benchmark | ns/op | B/op | allocs/op |
|---|---:|---:|---:|
| 100ScriptedMobsTick | 308,734 | 224,972 | 2,768 |
| TickContext/Scalars/Build | 824 | 832 | 4 |
| TickContext/Scalars/Call | 875 | 528 | 2 |
| TickContext/Scalars/PinnedCall | 184 | 0 | 0 |
| TickContext/Callbacks/Build | 917 | 832 | 4 |
| TickContext/Callbacks/Call | 1,320 | 976 | 10 |
| TickContext/Callbacks/PinnedCall | 185 | 0 | 0 |
| StringPipeline/Format | 2,263,389 | 356,508 | 44,601 |
| StringPipeline/Concat | 121,171 | 73,744 | 2 |
| StringPipeline/Gmatch | 1,057,208 | 160,568 | 10,010 |

## Where to start

- **Tick context.** In a separate three-second CPU profile of the 100-mob tick, `FrozenTable` accounted for 29% of samples and `buildPendingArguments` for 36% (cumulative). Build measures copying and sorting a prepared map. Call starts from a prebuilt value and includes conversion into the VM. Replacing four integers with callbacks adds eight allocations even when Lua reads only scalar fields. Look at `newHostGoFunctionWithReceiver` and `NewGoFunction` first. PinnedCall measures reuse of static data. The real tick creates callbacks that capture per-mob state, so pinning that whole context across mobs would change behavior.
- **Strings.** Each row processes 5,000 items from the [cross-engine workload](scripts.go) independently. Format sums output lengths, Concat joins a pinned list, and Gmatch scans a prepared string. A separate two-second Format profile attributed 55% of CPU samples to `stringlib.Format` including callees. The integer branch rebuilds a format specifier and calls `fmt.Sprintf` for each plain `%d`. Benchmark a direct decimal conversion there while preserving quota charges.

## Reproduce a profile

Use a single benchmark per profile. For the tick, substitute `^Benchmark100ScriptedMobsTick$` and use `-benchtime=3s`.

```sh
dir=$(mktemp -d)
go test ./pkg/luascript -run '^$' -bench '^BenchmarkStringPipeline$/^Format$' \
  -cpu=1 -benchtime=2s -o "$dir/pkg.test" \
  -cpuprofile="$dir/cpu" -memprofile="$dir/heap"
go tool pprof -top -cum "$dir/pkg.test" "$dir/cpu"
go tool pprof -top -alloc_objects "$dir/pkg.test" "$dir/heap"
```

## Reusing static arguments

Run `go test ./pkg/luascript -run '^$' -bench '^BenchmarkMobEmbedding$' -cpu=1 -benchmem`
to compare four ways of calling the same two leaves. The original
`Benchmark100ScriptedMobsTick` stays separate. Compile each leaf and pin its
immutable settings once per VM, outside the frame loop. For example, with
a compiled retreat leaf and a prepared VM:

```go
args, err := vm.Pin(luascript.FrozenTable(map[string]luascript.Value{
    "retreat_hp":       luascript.Int(30),
    "desired_distance": luascript.Int(6),
}))
if err != nil {
    return err
}
for _, mob := range mobs {
    ctx := newMobContext(mob) // fresh state and callbacks for this decision
    result, err := vm.Call1(retreat, luascript.CallOptions{}, ctx, args)
    if err != nil {
        return err // discard the staged action
    }
    // Validate the returned status before committing any staged action.
    applyDecision(mob, result)
}
```

Use `Call1` when only the first result matters. Use `Call` for multiple
results, an `EvalResult` (including usage), profiling or a result buffer.
Pins survive reset and retain data on the VM. Keep the set bounded and
avoid pinning callbacks that capture a mob. Pinning still charges the
conversion budget. Check limits with the actual argument combination.
In this example each pin includes its own conversion cache header, so
passing it after a fresh context costs 64 more metered bytes on amd64
even though Go allocates less per call.
