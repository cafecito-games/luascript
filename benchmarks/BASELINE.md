# Cross-Engine Benchmark Baseline

Initial cross-engine baseline recorded on commit `04c1d10` (`v0.3.0`), followed by post-optimization `luascript` results (issues #101 and #102) recorded on the same machine.

## Environment

- **CPU**: AMD Ryzen 7 PRO 8845HS w/ Radeon 780M Graphics (16 logical CPUs)
- **OS**: Linux 6.8.0-147-generic (`linux/amd64`)
- **Go**: `go1.27.0` (selected automatically via `GOTOOLCHAIN=auto` for `github.com/folbricht/glua v1.1.0`; root module targets Go 1.26)
- **Engines**:
  - `luascript`: `github.com/cafecito-games/luascript` (`04c1d10` baseline / post-#101/#102 on `1ce735a`, Lua 5.5)
  - `gopher_lua`: `github.com/yuin/gopher-lua v1.1.2` (Lua 5.1)
  - `lunar`: `github.com/mmcdole/lunar v0.1.3` (Lua 5.1)
  - `glua`: `github.com/folbricht/glua v1.1.0` (Lua 5.4)
  - `shopify_go_lua`: `github.com/Shopify/go-lua v0.0.0-20261007132305-3f823f845ff9` (Lua 5.2)

## How to Run

```bash
cd benchmarks
go test -v ./...
go test -run '^$' -bench=. -benchmem -benchtime=2s ./...
# luascript checked vs unchecked comparison (3 runs):
go test -run '^$' -bench='BenchmarkCrossEngine/.*/luascript' -benchmem -benchtime=2s -count=3
```

## Methodology Notes

- Every engine compiles each script once outside the benchmark loop and executes the precompiled form per iteration.
- `luascript` calls `vm.Reset(limits)` before every `vm.Eval`, matching the cost a pooled embedder pays, with `MaxExecutionUnits: 1<<40` and `MaxMemoryBytes: 1<<30` so metering remains active without tripping. No other engine performs an equivalent per-call VM reset.
- `luascript_unchecked` is identical to `luascript` (including per-iteration `vm.Reset(limits)`), but opts in to `luascript.VMOptions{UncheckedBytecode: true}`.
- `luascript_no_reset` omits `vm.Reset(limits)` to isolate `vm.Eval` cost (default checked mode).
- `gopher_lua` uses `Options{RegistrySize: 1024, RegistryMaxSize: 1 << 20, RegistryGrowStep: 4096}` because default registry bounds overflow during `table.concat` over 5,000 parts.
- `glua` wraps each script in `function run() ... end` and invokes it via `script.Func0[int64]("run")` with `Limits{Steps: 1<<40, AllocBytes: 1<<30}` so compilation is excluded from each iteration.
- `shopify_go_lua` skips `string_heavy` because it does not implement `string.gmatch`.
- `TestCrossEngineCorrectness` verifies all engines return the exact same `int64` result on every script across repeated invocations.

## Post-Optimization Results (#101, #102)

Recorded on the same machine (`AMD Ryzen 7 PRO 8845HS`, `linux/amd64`, `go1.27.0`) on top of `1ce735a` after #101 (call-boundary & hot-path inlining optimizations) and #102 (`luascript_unchecked` benchmark pair and unchecked run loop). Values below are the **median of 3 runs** (`-benchtime=2s -count=3`).

### Progression vs `04c1d10` (ns/op, median of 3)

| Script | `04c1d10` (`luascript`) | `luascript` (checked) | `luascript_unchecked` | Checked vs `04c1d10` | Unchecked vs `04c1d10` | Unchecked vs Checked |
|---|---:|---:|---:|---:|---:|---:|
| `fib_iter` | 224,977 | 176,605 | 166,826 | -21.5% | -25.8% | -5.5% |
| `fib_rec` | 3,582,342 | 3,032,805 | 2,916,108 | -15.3% | -18.6% | -3.8% |
| `table_heavy` | 6,162,631 | 5,386,079 | 5,178,099 | -12.6% | -16.0% | -3.9% |
| `string_heavy` | 2,990,938 | 3,260,003 | 3,041,446 | +9.0% | +1.7% | -6.7% |

### Allocations vs `04c1d10` (median of 3)

| Script | `04c1d10` (`luascript`) | `luascript` (checked) | `luascript_unchecked` |
|---|---:|---:|---:|
| `fib_iter` | 3 (224 B) | 3 (272 B) | 3 (272 B) |
| `fib_rec` | 6 (325 B) | 6 (375 B) | 6 (375 B) |
| `table_heavy` | 80,020 (5,737,973 B) | 40,019 (5,418,061 B) | 40,019 (5,418,049 B) |
| `string_heavy` | 54,637 (992,124 B) | 54,634 (992,203 B) | 54,634 (992,203 B) |

### Raw Output (Post-Optimization, `-benchtime=2s -count=3`)

```text
goos: linux
goarch: amd64
pkg: github.com/cafecito-games/luascript/benchmarks
cpu: AMD Ryzen 7 PRO 8845HS w/ Radeon 780M Graphics
BenchmarkCrossEngine/fib_iter/luascript-16         	   13723	    175107 ns/op	     272 B/op	       3 allocs/op
BenchmarkCrossEngine/fib_iter/luascript-16         	   13540	    176605 ns/op	     272 B/op	       3 allocs/op
BenchmarkCrossEngine/fib_iter/luascript-16         	   13369	    227253 ns/op	     272 B/op	       3 allocs/op
BenchmarkCrossEngine/fib_iter/luascript_unchecked-16         	   13161	    167964 ns/op	     272 B/op	       3 allocs/op
BenchmarkCrossEngine/fib_iter/luascript_unchecked-16         	   14276	    166776 ns/op	     272 B/op	       3 allocs/op
BenchmarkCrossEngine/fib_iter/luascript_unchecked-16         	   14256	    166826 ns/op	     272 B/op	       3 allocs/op
BenchmarkCrossEngine/fib_iter/luascript_no_reset-16          	   12664	    187226 ns/op	     272 B/op	       3 allocs/op
BenchmarkCrossEngine/fib_iter/luascript_no_reset-16          	   12930	    214720 ns/op	     272 B/op	       3 allocs/op
BenchmarkCrossEngine/fib_iter/luascript_no_reset-16          	    6980	    335809 ns/op	     272 B/op	       3 allocs/op
BenchmarkCrossEngine/fib_rec/luascript-16                    	     771	   3442127 ns/op	     376 B/op	       6 allocs/op
BenchmarkCrossEngine/fib_rec/luascript-16                    	     776	   3032805 ns/op	     375 B/op	       6 allocs/op
BenchmarkCrossEngine/fib_rec/luascript-16                    	     798	   3019393 ns/op	     375 B/op	       6 allocs/op
BenchmarkCrossEngine/fib_rec/luascript_unchecked-16          	     819	   2916740 ns/op	     375 B/op	       6 allocs/op
BenchmarkCrossEngine/fib_rec/luascript_unchecked-16          	     781	   2910377 ns/op	     375 B/op	       6 allocs/op
BenchmarkCrossEngine/fib_rec/luascript_unchecked-16          	     765	   2916108 ns/op	     376 B/op	       6 allocs/op
BenchmarkCrossEngine/fib_rec/luascript_no_reset-16           	     796	   2997859 ns/op	     375 B/op	       6 allocs/op
BenchmarkCrossEngine/fib_rec/luascript_no_reset-16           	     800	   3002821 ns/op	     375 B/op	       6 allocs/op
BenchmarkCrossEngine/fib_rec/luascript_no_reset-16           	     800	   3005465 ns/op	     375 B/op	       6 allocs/op
BenchmarkCrossEngine/table_heavy/luascript-16                	     438	   5374988 ns/op	 5418075 B/op	   40019 allocs/op
BenchmarkCrossEngine/table_heavy/luascript-16                	     442	   5430183 ns/op	 5418048 B/op	   40019 allocs/op
BenchmarkCrossEngine/table_heavy/luascript-16                	     441	   5386079 ns/op	 5418061 B/op	   40019 allocs/op
BenchmarkCrossEngine/table_heavy/luascript_unchecked-16      	     468	   5178099 ns/op	 5418049 B/op	   40019 allocs/op
BenchmarkCrossEngine/table_heavy/luascript_unchecked-16      	     463	   5184287 ns/op	 5418048 B/op	   40019 allocs/op
BenchmarkCrossEngine/table_heavy/luascript_unchecked-16      	     476	   5059526 ns/op	 5418051 B/op	   40019 allocs/op
BenchmarkCrossEngine/table_heavy/luascript_no_reset-16       	     453	   5220034 ns/op	 5418050 B/op	   40019 allocs/op
BenchmarkCrossEngine/table_heavy/luascript_no_reset-16       	     451	   5352391 ns/op	 5418051 B/op	   40019 allocs/op
BenchmarkCrossEngine/table_heavy/luascript_no_reset-16       	     445	   5168766 ns/op	 5418048 B/op	   40019 allocs/op
BenchmarkCrossEngine/string_heavy/luascript-16               	     709	   3256982 ns/op	  992203 B/op	   54634 allocs/op
BenchmarkCrossEngine/string_heavy/luascript-16               	     759	   3260003 ns/op	  992199 B/op	   54634 allocs/op
BenchmarkCrossEngine/string_heavy/luascript-16               	     766	   3408910 ns/op	  992211 B/op	   54634 allocs/op
BenchmarkCrossEngine/string_heavy/luascript_unchecked-16     	     366	   5796627 ns/op	  992383 B/op	   54635 allocs/op
BenchmarkCrossEngine/string_heavy/luascript_unchecked-16     	     789	   3041446 ns/op	  992203 B/op	   54634 allocs/op
BenchmarkCrossEngine/string_heavy/luascript_unchecked-16     	     762	   2923931 ns/op	  992202 B/op	   54634 allocs/op
BenchmarkCrossEngine/string_heavy/luascript_no_reset-16      	     780	   3100411 ns/op	  992193 B/op	   54634 allocs/op
BenchmarkCrossEngine/string_heavy/luascript_no_reset-16      	     766	   3088382 ns/op	  992194 B/op	   54634 allocs/op
BenchmarkCrossEngine/string_heavy/luascript_no_reset-16      	     786	   3055777 ns/op	  992190 B/op	   54634 allocs/op
```

## Cross-Engine Baseline (`04c1d10`, `v0.3.0`)

### Summary (ns/op)

| Script | luascript | luascript (no reset) | gopher-lua | lunar | glua | Shopify go-lua |
|---|---:|---:|---:|---:|---:|---:|
| `fib_iter` | 224,977 | 224,921 | 293,206 | 92,654 | 69,470 | 440,064 |
| `fib_rec` | 3,582,342 | 3,546,486 | 3,004,172 | 1,975,329 | 719,759 | 2,764,818 |
| `table_heavy` | 6,162,631 | 6,196,932 | 12,237,266 | 5,325,035 | 4,059,673 | 8,783,430 |
| `string_heavy` | 2,990,938 | 3,017,874 | 6,718,023 | 2,828,656 | 1,404,503 | n/a |

### Allocations (allocs/op, B/op)

| Script | luascript | gopher-lua | lunar | glua | Shopify go-lua |
|---|---:|---:|---:|---:|---:|
| `fib_iter` | 3 (224 B) | 331 (85,536 B) | 0 (0 B) | 0 (0 B) | 37,005 (296,161 B) |
| `fib_rec` | 6 (325 B) | 18 (4,735 B) | 3 (117 B) | 2 (64 B) | 75,030 (600,414 B) |
| `table_heavy` | 80,020 (5,737,973 B) | 225,006 (18,844,619 B) | 40,037 (5,311,728 B) | 40,017 (5,215,380 B) | 260,025 (11,370,420 B) |
| `string_heavy` | 54,637 (992,124 B) | 123,652 (2,099,273 B) | 10,080 (974,388 B) | 10,039 (952,989 B) | n/a |

### Raw Output

```text
goos: linux
goarch: amd64
pkg: github.com/cafecito-games/luascript/benchmarks
cpu: AMD Ryzen 7 PRO 8845HS w/ Radeon 780M Graphics
BenchmarkCrossEngine/fib_iter/luascript-16         	   10000	    224977 ns/op	     224 B/op	       3 allocs/op
BenchmarkCrossEngine/fib_iter/luascript_no_reset-16         	   10000	    224921 ns/op	     224 B/op	       3 allocs/op
BenchmarkCrossEngine/fib_iter/gopher_lua-16                 	    8053	    293206 ns/op	   85536 B/op	     331 allocs/op
BenchmarkCrossEngine/fib_iter/lunar-16                      	   25820	     92654 ns/op	       0 B/op	       0 allocs/op
BenchmarkCrossEngine/fib_iter/glua-16                       	   35134	     69470 ns/op	       0 B/op	       0 allocs/op
BenchmarkCrossEngine/fib_iter/shopify_go_lua-16             	    5480	    440064 ns/op	  296161 B/op	   37005 allocs/op
BenchmarkCrossEngine/fib_rec/luascript-16                   	     660	   3582342 ns/op	     325 B/op	       6 allocs/op
BenchmarkCrossEngine/fib_rec/luascript_no_reset-16          	     664	   3546486 ns/op	     325 B/op	       6 allocs/op
BenchmarkCrossEngine/fib_rec/gopher_lua-16                  	     784	   3004172 ns/op	    4735 B/op	      18 allocs/op
BenchmarkCrossEngine/fib_rec/lunar-16                       	    1347	   1975329 ns/op	     117 B/op	       3 allocs/op
BenchmarkCrossEngine/fib_rec/glua-16                        	    2864	    719759 ns/op	      64 B/op	       2 allocs/op
BenchmarkCrossEngine/fib_rec/shopify_go_lua-16              	     877	   2764818 ns/op	  600414 B/op	   75030 allocs/op
BenchmarkCrossEngine/table_heavy/luascript-16               	     381	   6162631 ns/op	 5737973 B/op	   80020 allocs/op
BenchmarkCrossEngine/table_heavy/luascript_no_reset-16      	     390	   6196932 ns/op	 5737958 B/op	   80020 allocs/op
BenchmarkCrossEngine/table_heavy/gopher_lua-16              	     194	  12237266 ns/op	18844619 B/op	  225006 allocs/op
BenchmarkCrossEngine/table_heavy/lunar-16                   	     429	   5325035 ns/op	 5311728 B/op	   40037 allocs/op
BenchmarkCrossEngine/table_heavy/glua-16                    	     615	   4059673 ns/op	 5215380 B/op	   40017 allocs/op
BenchmarkCrossEngine/table_heavy/shopify_go_lua-16          	     272	   8783430 ns/op	11370420 B/op	  260025 allocs/op
BenchmarkCrossEngine/string_heavy/luascript-16              	     792	   2990938 ns/op	  992124 B/op	   54637 allocs/op
BenchmarkCrossEngine/string_heavy/luascript_no_reset-16     	     800	   3017874 ns/op	  992126 B/op	   54637 allocs/op
BenchmarkCrossEngine/string_heavy/gopher_lua-16             	     357	   6718023 ns/op	 2099273 B/op	  123652 allocs/op
BenchmarkCrossEngine/string_heavy/lunar-16                  	     873	   2828656 ns/op	  974388 B/op	   10080 allocs/op
BenchmarkCrossEngine/string_heavy/glua-16                   	    1762	   1404503 ns/op	  952989 B/op	   10039 allocs/op
```
