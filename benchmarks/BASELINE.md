# Cross-Engine Benchmark Baseline

Recorded on commit `1ce735a`, which is the first baseline taken after the
performance and feature work of #99.

## Environment

- **CPU**: AMD Ryzen 7 PRO 8845HS w/ Radeon 780M Graphics (16 logical CPUs)
- **OS**: Linux 6.8.0-147-generic (`linux/amd64`)
- **Go**: `go1.27.0` (selected automatically via `GOTOOLCHAIN=auto` for `github.com/folbricht/glua v1.1.0`; root module targets Go 1.26)
- **Machine state**: idle, load average below 0.1 at the start of the run. This matters: see Methodology.
- **Engines**:
  - `luascript`: `github.com/cafecito-games/luascript` (`1ce735a`, Lua 5.5)
  - `gopher_lua`: `github.com/yuin/gopher-lua v1.1.2` (Lua 5.1)
  - `lunar`: `github.com/mmcdole/lunar v0.1.3` (Lua 5.1)
  - `glua`: `github.com/folbricht/glua v1.1.0` (Lua 5.4)
  - `shopify_go_lua`: `github.com/Shopify/go-lua v0.0.0-20261007132305-3f823f845ff9` (Lua 5.2)

## How to Run

```bash
cd benchmarks
go test -v ./...
go test -run '^$' -bench=. -benchmem -benchtime=2s -count=5 ./...
```

## Methodology Notes

- **Every figure below is the median of five runs.** The previous baseline was a
  single run, which is not enough: on this machine, otherwise idle, `fib_iter`
  varied by 25% between repetitions of the same binary (186,090 to 233,412
  ns/op). Comparing single runs at that spread invents differences that are not
  there. Per-script spread across the five runs, for `luascript`:
  `fib_iter` 1.25x, `fib_rec` 1.06x, `table_heavy` 1.05x, `string_heavy` 1.01x.
- Allocation counts are reported as measured; they do not vary between runs and
  are the load-independent way to compare engines.
- Every engine compiles each script once outside the benchmark loop and executes the precompiled form per iteration.
- `luascript` calls `vm.Reset(limits)` before every `vm.Eval`, matching the cost a pooled embedder pays, with `MaxExecutionUnits: 1<<40` and `MaxMemoryBytes: 1<<30` so metering remains active without tripping. No other engine performs an equivalent per-call VM reset.
- `luascript_no_reset` omits `vm.Reset(limits)` to isolate `vm.Eval` cost.
- `luascript_unchecked` sets `VMOptions.UncheckedBytecode`, which is off by default.
- `gopher_lua` uses `Options{RegistrySize: 1024, RegistryMaxSize: 1 << 20, RegistryGrowStep: 4096}` because default registry bounds overflow during `table.concat` over 5,000 parts.
- `glua` wraps each script in `function run() ... end` and invokes it via `script.Func0[int64]("run")` with `Limits{Steps: 1<<40, AllocBytes: 1<<30}` so compilation is excluded from each iteration.
- `shopify_go_lua` skips `string_heavy` because it does not implement `string.gmatch`.
- `TestCrossEngineCorrectness` verifies all engines return the exact same `int64` result on every script across repeated invocations.

## Summary (ns/op, median of five runs)

| Script | luascript | luascript (no reset) | luascript (unchecked) | gopher-lua | lunar | glua | Shopify go-lua |
|---|---:|---:|---:|---:|---:|---:|---:|
| `fib_iter` | 192,165 | 189,553 | 180,663 | 296,774 | 98,893 | 69,494 | 450,197 |
| `fib_rec` | 3,419,398 | 3,431,894 | 3,160,793 | 3,103,607 | 1,850,611 | 776,833 | 2,882,283 |
| `table_heavy` | 5,026,687 | 5,007,841 | 4,860,908 | 12,627,002 | 5,572,032 | 4,154,732 | 8,876,699 |
| `string_heavy` | 3,302,834 | 3,305,414 | 3,458,400 | 6,899,648 | 2,826,041 | 1,407,706 | n/a |

## Allocations (allocs/op, B/op)

| Script | luascript | luascript (unchecked) | gopher-lua | lunar | glua | Shopify go-lua |
|---|---:|---:|---:|---:|---:|---:|
| `fib_iter` | 3 (272 B) | 3 (272 B) | 331 (85,536 B) | 0 (0 B) | 0 (0 B) | 37,005 (296,161 B) |
| `fib_rec` | 6 (377 B) | 6 (376 B) | 18 (4,735 B) | 3 (118 B) | 2 (64 B) | 75,030 (600,415 B) |
| `table_heavy` | 40,019 (5,418,045 B) | 40,019 (5,418,045 B) | 225,006 (18,844,616 B) | 40,038 (5,311,745 B) | 40,017 (5,215,370 B) | 260,025 (11,370,421 B) |
| `string_heavy` | 54,634 (992,193 B) | 54,634 (992,228 B) | 123,652 (2,099,451 B) | 10,080 (974,299 B) | 10,039 (952,992 B) | n/a |

## Change Since `04c1d10` (`v0.3.0`)

The previous baseline is a single run, so these deltas mix real change with
that run's noise. The allocation column does not have that problem.

| Script | `04c1d10` ns/op | this commit, median | Delta | `04c1d10` allocs/op | now |
|---|---:|---:|---:|---:|---:|
| `fib_iter` | 224,977 | 192,165 | -14.6% | 3 | 3 |
| `fib_rec` | 3,582,342 | 3,419,398 | -4.5% | 6 | 6 |
| `table_heavy` | 6,162,631 | 5,026,687 | -18.4% | 80,020 | 40,019 |
| `string_heavy` | 2,990,938 | 3,302,834 | +10.4% | 54,637 | 54,634 |

`table_heavy` lost half its allocations, as intended. `string_heavy` is the one
regression and is tracked in
[#101](https://github.com/cafecito-games/luascript/issues/101); it is recorded
here rather than smoothed over.

## What `UncheckedBytecode` Buys

`VMOptions.UncheckedBytecode` is off by default, so the `luascript` row above is
the configuration an embedder gets without asking. Against that row:

| Script | checked (default) | unchecked | Delta |
|---|---:|---:|---:|
| `fib_iter` | 192,165 | 180,663 | -6.0% |
| `fib_rec` | 3,419,398 | 3,160,793 | -7.6% |
| `table_heavy` | 5,026,687 | 4,860,908 | -3.3% |
| `string_heavy` | 3,302,834 | 3,458,400 | +4.7% |

It helps call-heavy and loop-heavy code and does nothing for string work, where
time goes to the library rather than to bytecode dispatch. Whether to make it the
default is #102.

## Raw Output

```text
goos: linux
goarch: amd64
pkg: github.com/cafecito-games/luascript/benchmarks
cpu: AMD Ryzen 7 PRO 8845HS w/ Radeon 780M Graphics
BenchmarkCrossEngine/fib_iter/luascript-16         	   12846	    205929 ns/op	     272 B/op	       3 allocs/op
BenchmarkCrossEngine/fib_iter/luascript-16         	   10000	    233412 ns/op	     272 B/op	       3 allocs/op
BenchmarkCrossEngine/fib_iter/luascript-16         	   12765	    186472 ns/op	     272 B/op	       3 allocs/op
BenchmarkCrossEngine/fib_iter/luascript-16         	   12889	    186090 ns/op	     272 B/op	       3 allocs/op
BenchmarkCrossEngine/fib_iter/luascript-16         	   12682	    192165 ns/op	     272 B/op	       3 allocs/op
BenchmarkCrossEngine/fib_iter/luascript_no_reset-16         	   12132	    208436 ns/op	     272 B/op	       3 allocs/op
BenchmarkCrossEngine/fib_iter/luascript_no_reset-16         	   12715	    187874 ns/op	     272 B/op	       3 allocs/op
BenchmarkCrossEngine/fib_iter/luascript_no_reset-16         	   12796	    189718 ns/op	     272 B/op	       3 allocs/op
BenchmarkCrossEngine/fib_iter/luascript_no_reset-16         	   12657	    189553 ns/op	     272 B/op	       3 allocs/op
BenchmarkCrossEngine/fib_iter/luascript_no_reset-16         	   12673	    188871 ns/op	     272 B/op	       3 allocs/op
BenchmarkCrossEngine/fib_iter/luascript_unchecked-16        	   13924	    180663 ns/op	     272 B/op	       3 allocs/op
BenchmarkCrossEngine/fib_iter/luascript_unchecked-16        	   13558	    177221 ns/op	     272 B/op	       3 allocs/op
BenchmarkCrossEngine/fib_iter/luascript_unchecked-16        	   13119	    186994 ns/op	     272 B/op	       3 allocs/op
BenchmarkCrossEngine/fib_iter/luascript_unchecked-16        	   12918	    183301 ns/op	     272 B/op	       3 allocs/op
BenchmarkCrossEngine/fib_iter/luascript_unchecked-16        	   13606	    173244 ns/op	     272 B/op	       3 allocs/op
BenchmarkCrossEngine/fib_iter/gopher_lua-16                 	    7954	    297211 ns/op	   85536 B/op	     331 allocs/op
BenchmarkCrossEngine/fib_iter/gopher_lua-16                 	    7842	    300353 ns/op	   85536 B/op	     331 allocs/op
BenchmarkCrossEngine/fib_iter/gopher_lua-16                 	    8065	    295062 ns/op	   85536 B/op	     331 allocs/op
BenchmarkCrossEngine/fib_iter/gopher_lua-16                 	    8187	    296774 ns/op	   85536 B/op	     331 allocs/op
BenchmarkCrossEngine/fib_iter/gopher_lua-16                 	    8322	    295851 ns/op	   85536 B/op	     331 allocs/op
BenchmarkCrossEngine/fib_iter/lunar-16                      	   24592	     97660 ns/op	       0 B/op	       0 allocs/op
BenchmarkCrossEngine/fib_iter/lunar-16                      	   25371	    100497 ns/op	       0 B/op	       0 allocs/op
BenchmarkCrossEngine/fib_iter/lunar-16                      	   24061	     98101 ns/op	       0 B/op	       0 allocs/op
BenchmarkCrossEngine/fib_iter/lunar-16                      	   23760	     98893 ns/op	       0 B/op	       0 allocs/op
BenchmarkCrossEngine/fib_iter/lunar-16                      	   23872	    101698 ns/op	       0 B/op	       0 allocs/op
BenchmarkCrossEngine/fib_iter/glua-16                       	   34438	     68654 ns/op	       0 B/op	       0 allocs/op
BenchmarkCrossEngine/fib_iter/glua-16                       	   35181	     68201 ns/op	       0 B/op	       0 allocs/op
BenchmarkCrossEngine/fib_iter/glua-16                       	   34944	     69494 ns/op	       0 B/op	       0 allocs/op
BenchmarkCrossEngine/fib_iter/glua-16                       	   35200	     70114 ns/op	       0 B/op	       0 allocs/op
BenchmarkCrossEngine/fib_iter/glua-16                       	   34536	     70943 ns/op	       0 B/op	       0 allocs/op
BenchmarkCrossEngine/fib_iter/shopify_go_lua-16             	    4776	    449047 ns/op	  296161 B/op	   37005 allocs/op
BenchmarkCrossEngine/fib_iter/shopify_go_lua-16             	    5500	    450197 ns/op	  296161 B/op	   37005 allocs/op
BenchmarkCrossEngine/fib_iter/shopify_go_lua-16             	    5204	    559480 ns/op	  296163 B/op	   37005 allocs/op
BenchmarkCrossEngine/fib_iter/shopify_go_lua-16             	    4856	    447017 ns/op	  296161 B/op	   37005 allocs/op
BenchmarkCrossEngine/fib_iter/shopify_go_lua-16             	    4968	    451317 ns/op	  296161 B/op	   37005 allocs/op
BenchmarkCrossEngine/fib_rec/luascript-16                   	     718	   3303728 ns/op	     377 B/op	       6 allocs/op
BenchmarkCrossEngine/fib_rec/luascript-16                   	     728	   3292980 ns/op	     377 B/op	       6 allocs/op
BenchmarkCrossEngine/fib_rec/luascript-16                   	     724	   3500967 ns/op	     377 B/op	       6 allocs/op
BenchmarkCrossEngine/fib_rec/luascript-16                   	     674	   3494565 ns/op	     378 B/op	       6 allocs/op
BenchmarkCrossEngine/fib_rec/luascript-16                   	     708	   3419398 ns/op	     377 B/op	       6 allocs/op
BenchmarkCrossEngine/fib_rec/luascript_no_reset-16          	     613	   5656579 ns/op	     380 B/op	       6 allocs/op
BenchmarkCrossEngine/fib_rec/luascript_no_reset-16          	     684	   3878213 ns/op	     378 B/op	       6 allocs/op
BenchmarkCrossEngine/fib_rec/luascript_no_reset-16          	     691	   3375572 ns/op	     377 B/op	       6 allocs/op
BenchmarkCrossEngine/fib_rec/luascript_no_reset-16          	     712	   3431894 ns/op	     377 B/op	       6 allocs/op
BenchmarkCrossEngine/fib_rec/luascript_no_reset-16          	     696	   3366211 ns/op	     377 B/op	       6 allocs/op
BenchmarkCrossEngine/fib_rec/luascript_unchecked-16         	     763	   3185337 ns/op	     376 B/op	       6 allocs/op
BenchmarkCrossEngine/fib_rec/luascript_unchecked-16         	     751	   3164722 ns/op	     376 B/op	       6 allocs/op
BenchmarkCrossEngine/fib_rec/luascript_unchecked-16         	     758	   3149479 ns/op	     376 B/op	       6 allocs/op
BenchmarkCrossEngine/fib_rec/luascript_unchecked-16         	     757	   3145915 ns/op	     376 B/op	       6 allocs/op
BenchmarkCrossEngine/fib_rec/luascript_unchecked-16         	     758	   3160793 ns/op	     376 B/op	       6 allocs/op
BenchmarkCrossEngine/fib_rec/gopher_lua-16                  	     764	   3080847 ns/op	    4735 B/op	      18 allocs/op
BenchmarkCrossEngine/fib_rec/gopher_lua-16                  	     768	   3096921 ns/op	    4735 B/op	      18 allocs/op
BenchmarkCrossEngine/fib_rec/gopher_lua-16                  	     770	   3109427 ns/op	    4735 B/op	      18 allocs/op
BenchmarkCrossEngine/fib_rec/gopher_lua-16                  	     765	   3103607 ns/op	    4735 B/op	      18 allocs/op
BenchmarkCrossEngine/fib_rec/gopher_lua-16                  	     775	   3109735 ns/op	    4735 B/op	      18 allocs/op
BenchmarkCrossEngine/fib_rec/lunar-16                       	    1282	   1850440 ns/op	     118 B/op	       3 allocs/op
BenchmarkCrossEngine/fib_rec/lunar-16                       	    1282	   1828767 ns/op	     118 B/op	       3 allocs/op
BenchmarkCrossEngine/fib_rec/lunar-16                       	    1249	   1850611 ns/op	     119 B/op	       3 allocs/op
BenchmarkCrossEngine/fib_rec/lunar-16                       	    1244	   1852954 ns/op	     119 B/op	       3 allocs/op
BenchmarkCrossEngine/fib_rec/lunar-16                       	    1279	   1882720 ns/op	     118 B/op	       3 allocs/op
BenchmarkCrossEngine/fib_rec/glua-16                        	    2893	    772748 ns/op	      64 B/op	       2 allocs/op
BenchmarkCrossEngine/fib_rec/glua-16                        	    3013	    782010 ns/op	      64 B/op	       2 allocs/op
BenchmarkCrossEngine/fib_rec/glua-16                        	    3271	    760581 ns/op	      64 B/op	       2 allocs/op
BenchmarkCrossEngine/fib_rec/glua-16                        	    2649	   1172458 ns/op	      64 B/op	       2 allocs/op
BenchmarkCrossEngine/fib_rec/glua-16                        	    3127	    776833 ns/op	      64 B/op	       2 allocs/op
BenchmarkCrossEngine/fib_rec/shopify_go_lua-16              	     787	   3269869 ns/op	  600417 B/op	   75030 allocs/op
BenchmarkCrossEngine/fib_rec/shopify_go_lua-16              	     852	   2856153 ns/op	  600415 B/op	   75030 allocs/op
BenchmarkCrossEngine/fib_rec/shopify_go_lua-16              	     832	   2882545 ns/op	  600416 B/op	   75030 allocs/op
BenchmarkCrossEngine/fib_rec/shopify_go_lua-16              	     817	   2882283 ns/op	  600416 B/op	   75030 allocs/op
BenchmarkCrossEngine/fib_rec/shopify_go_lua-16              	     810	   2832463 ns/op	  600415 B/op	   75030 allocs/op
BenchmarkCrossEngine/table_heavy/luascript-16               	     477	   4895803 ns/op	 5418046 B/op	   40019 allocs/op
BenchmarkCrossEngine/table_heavy/luascript-16               	     477	   5125646 ns/op	 5418044 B/op	   40019 allocs/op
BenchmarkCrossEngine/table_heavy/luascript-16               	     435	   5079716 ns/op	 5418048 B/op	   40019 allocs/op
BenchmarkCrossEngine/table_heavy/luascript-16               	     475	   5002949 ns/op	 5418046 B/op	   40019 allocs/op
BenchmarkCrossEngine/table_heavy/luascript-16               	     466	   5026687 ns/op	 5418045 B/op	   40019 allocs/op
BenchmarkCrossEngine/table_heavy/luascript_no_reset-16      	     484	   4946031 ns/op	 5418045 B/op	   40019 allocs/op
BenchmarkCrossEngine/table_heavy/luascript_no_reset-16      	     489	   5007841 ns/op	 5418045 B/op	   40019 allocs/op
BenchmarkCrossEngine/table_heavy/luascript_no_reset-16      	     466	   5012259 ns/op	 5418045 B/op	   40019 allocs/op
BenchmarkCrossEngine/table_heavy/luascript_no_reset-16      	     476	   5043654 ns/op	 5418046 B/op	   40019 allocs/op
BenchmarkCrossEngine/table_heavy/luascript_no_reset-16      	     451	   4956325 ns/op	 5418046 B/op	   40019 allocs/op
BenchmarkCrossEngine/table_heavy/luascript_unchecked-16     	     465	   4860908 ns/op	 5418045 B/op	   40019 allocs/op
BenchmarkCrossEngine/table_heavy/luascript_unchecked-16     	     489	   4861611 ns/op	 5418044 B/op	   40019 allocs/op
BenchmarkCrossEngine/table_heavy/luascript_unchecked-16     	     502	   4876407 ns/op	 5418046 B/op	   40019 allocs/op
BenchmarkCrossEngine/table_heavy/luascript_unchecked-16     	     490	   4830361 ns/op	 5418046 B/op	   40019 allocs/op
BenchmarkCrossEngine/table_heavy/luascript_unchecked-16     	     481	   4788720 ns/op	 5418045 B/op	   40019 allocs/op
BenchmarkCrossEngine/table_heavy/gopher_lua-16              	     194	  12554683 ns/op	18844620 B/op	  225006 allocs/op
BenchmarkCrossEngine/table_heavy/gopher_lua-16              	     189	  12586243 ns/op	18844616 B/op	  225006 allocs/op
BenchmarkCrossEngine/table_heavy/gopher_lua-16              	     188	  12648953 ns/op	18844615 B/op	  225006 allocs/op
BenchmarkCrossEngine/table_heavy/gopher_lua-16              	     189	  12627002 ns/op	18844618 B/op	  225006 allocs/op
BenchmarkCrossEngine/table_heavy/gopher_lua-16              	     188	  12641073 ns/op	18844616 B/op	  225006 allocs/op
BenchmarkCrossEngine/table_heavy/lunar-16                   	     447	   5395245 ns/op	 5311759 B/op	   40037 allocs/op
BenchmarkCrossEngine/table_heavy/lunar-16                   	     429	   5569879 ns/op	 5311732 B/op	   40037 allocs/op
BenchmarkCrossEngine/table_heavy/lunar-16                   	     410	   5572032 ns/op	 5311700 B/op	   40037 allocs/op
BenchmarkCrossEngine/table_heavy/lunar-16                   	     415	   8604711 ns/op	 5311741 B/op	   40038 allocs/op
BenchmarkCrossEngine/table_heavy/lunar-16                   	     433	   6224810 ns/op	 5311745 B/op	   40038 allocs/op
BenchmarkCrossEngine/table_heavy/glua-16                    	     567	   4198260 ns/op	 5215373 B/op	   40017 allocs/op
BenchmarkCrossEngine/table_heavy/glua-16                    	     578	   4195885 ns/op	 5215387 B/op	   40017 allocs/op
BenchmarkCrossEngine/table_heavy/glua-16                    	     578	   4102882 ns/op	 5215360 B/op	   40017 allocs/op
BenchmarkCrossEngine/table_heavy/glua-16                    	     590	   4154732 ns/op	 5215383 B/op	   40017 allocs/op
BenchmarkCrossEngine/table_heavy/glua-16                    	     570	   4133898 ns/op	 5215370 B/op	   40017 allocs/op
BenchmarkCrossEngine/table_heavy/shopify_go_lua-16          	     274	  10416806 ns/op	11370434 B/op	  260025 allocs/op
BenchmarkCrossEngine/table_heavy/shopify_go_lua-16          	     260	   8939458 ns/op	11370427 B/op	  260025 allocs/op
BenchmarkCrossEngine/table_heavy/shopify_go_lua-16          	     265	   8876699 ns/op	11370419 B/op	  260025 allocs/op
BenchmarkCrossEngine/table_heavy/shopify_go_lua-16          	     268	   8841505 ns/op	11370421 B/op	  260025 allocs/op
BenchmarkCrossEngine/table_heavy/shopify_go_lua-16          	     268	   8807530 ns/op	11370421 B/op	  260025 allocs/op
BenchmarkCrossEngine/string_heavy/luascript-16              	     727	   3298530 ns/op	  992193 B/op	   54634 allocs/op
BenchmarkCrossEngine/string_heavy/luascript-16              	     736	   3302834 ns/op	  992200 B/op	   54634 allocs/op
BenchmarkCrossEngine/string_heavy/luascript-16              	     729	   3303207 ns/op	  992195 B/op	   54634 allocs/op
BenchmarkCrossEngine/string_heavy/luascript-16              	     710	   3305648 ns/op	  992198 B/op	   54634 allocs/op
BenchmarkCrossEngine/string_heavy/luascript-16              	     723	   3257488 ns/op	  992193 B/op	   54634 allocs/op
BenchmarkCrossEngine/string_heavy/luascript_no_reset-16     	     730	   3275266 ns/op	  992197 B/op	   54634 allocs/op
BenchmarkCrossEngine/string_heavy/luascript_no_reset-16     	     721	   3311262 ns/op	  992196 B/op	   54634 allocs/op
BenchmarkCrossEngine/string_heavy/luascript_no_reset-16     	     730	   3300639 ns/op	  992198 B/op	   54634 allocs/op
BenchmarkCrossEngine/string_heavy/luascript_no_reset-16     	     728	   3305414 ns/op	  992202 B/op	   54634 allocs/op
BenchmarkCrossEngine/string_heavy/luascript_no_reset-16     	     730	   3329181 ns/op	  992199 B/op	   54634 allocs/op
BenchmarkCrossEngine/string_heavy/luascript_unchecked-16    	     780	   3153388 ns/op	  992191 B/op	   54634 allocs/op
BenchmarkCrossEngine/string_heavy/luascript_unchecked-16    	     769	   3154703 ns/op	  992190 B/op	   54634 allocs/op
BenchmarkCrossEngine/string_heavy/luascript_unchecked-16    	     763	   3458400 ns/op	  992228 B/op	   54634 allocs/op
BenchmarkCrossEngine/string_heavy/luascript_unchecked-16    	     540	   3944179 ns/op	  992228 B/op	   54634 allocs/op
BenchmarkCrossEngine/string_heavy/luascript_unchecked-16    	     597	   3884827 ns/op	  992228 B/op	   54634 allocs/op
BenchmarkCrossEngine/string_heavy/gopher_lua-16             	     327	   6737015 ns/op	 2099437 B/op	  123653 allocs/op
BenchmarkCrossEngine/string_heavy/gopher_lua-16             	     355	   6817861 ns/op	 2099358 B/op	  123653 allocs/op
BenchmarkCrossEngine/string_heavy/gopher_lua-16             	     357	   6899648 ns/op	 2099360 B/op	  123653 allocs/op
BenchmarkCrossEngine/string_heavy/gopher_lua-16             	     348	   7046178 ns/op	 2099362 B/op	  123652 allocs/op
BenchmarkCrossEngine/string_heavy/gopher_lua-16             	     325	   7182012 ns/op	 2099451 B/op	  123652 allocs/op
BenchmarkCrossEngine/string_heavy/lunar-16                  	     757	   4673292 ns/op	  974357 B/op	   10080 allocs/op
BenchmarkCrossEngine/string_heavy/lunar-16                  	     819	   3201225 ns/op	  974392 B/op	   10080 allocs/op
BenchmarkCrossEngine/string_heavy/lunar-16                  	     810	   2808809 ns/op	  974388 B/op	   10080 allocs/op
BenchmarkCrossEngine/string_heavy/lunar-16                  	     860	   2818011 ns/op	  974302 B/op	   10080 allocs/op
BenchmarkCrossEngine/string_heavy/lunar-16                  	     824	   2826041 ns/op	  974299 B/op	   10080 allocs/op
BenchmarkCrossEngine/string_heavy/glua-16                   	    1711	   1402501 ns/op	  952990 B/op	   10039 allocs/op
BenchmarkCrossEngine/string_heavy/glua-16                   	    1702	   1408135 ns/op	  952990 B/op	   10039 allocs/op
BenchmarkCrossEngine/string_heavy/glua-16                   	    1678	   1407406 ns/op	  952990 B/op	   10039 allocs/op
BenchmarkCrossEngine/string_heavy/glua-16                   	    1797	   1407706 ns/op	  952992 B/op	   10039 allocs/op
BenchmarkCrossEngine/string_heavy/glua-16                   	    1688	   1413646 ns/op	  952992 B/op	   10039 allocs/op
```
