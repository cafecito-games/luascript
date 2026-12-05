package luascript_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

func TestExecutionUnitsExactRegression(t *testing.T) {
	cases := []struct {
		name          string
		source        string
		expectedUnits uint64
		expectedMem   uint64
		expectedFirst int64
	}{
		{
			name: "iterative_fibonacci",
			source: `
local sum = 0
for iter = 1, 20 do
  local a, b = 0, 1
  for i = 1, 30 do
    a, b = b, a + b
  end
  sum = sum + a
end
return sum
`,
			expectedUnits: 2568,
			expectedMem:   120,
			expectedFirst: 16640800,
		},
		{
			name: "recursive_fibonacci",
			source: `
local function fib(n)
  if n < 2 then return n end
  return fib(n - 1) + fib(n - 2)
end
return fib(14)
`,
			expectedUnits: 10365,
			expectedMem:   208,
			expectedFirst: 377,
		},
		{
			name: "tables_and_metamethods",
			source: `
local mt = {
  __add = function(a, b) return {v = a.v + b.v} end,
  __index = function(_, k) return k == "extra" and 7 or nil end,
}
local list = {}
for i = 1, 25 do
  local item = setmetatable({v = i}, mt)
  list[i] = (item + item).v + item.extra
end
local total = 0
for i = 1, #list do
  total = total + list[i]
end
return total
`,
			expectedUnits: 1131,
			expectedMem:   10736,
			expectedFirst: 825,
		},
		{
			name: "closures_varargs_pcall_close",
			source: `
local closed = 0
local function make_adder(base)
  return function(...)
    local acc = base
    local args = {...}
    for i = 1, #args do
      acc = acc + args[i]
    end
    return acc
  end
end
local function run()
  local guard <close> = setmetatable({}, {
    __close = function() closed = closed + 1 end,
  })
  local ok, err = pcall(function() error("boom") end)
  local adder = make_adder(10)
  return adder(1, 2, 3, 4) + (ok and 0 or 100) + closed
end
return run(), closed
`,
			expectedUnits: 132,
			expectedMem:   2933,
			expectedFirst: 120,
		},
	}

	limits := luascript.Limits{
		MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
		MaxExecutionUnits: 10_000_000,
		MaxMemoryBytes:    luascript.DefaultMaxMemoryBytes,
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			chunk, err := luascript.Compile(tc.name, []byte(tc.source), luascript.CompileOptions{})
			require.NoError(t, err)
			vm, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
			require.NoError(t, err)
			res, err := vm.Eval(chunk, luascript.CallOptions{})
			require.NoError(t, err)
			require.NotEmpty(t, res.Values)
			val, ok := res.Values[0].AsInt()
			require.True(t, ok)
			assert.Equal(t, tc.expectedFirst, val)
			assert.Equal(t, tc.expectedUnits, res.Usage.ExecutionUnits)
			assert.Equal(t, tc.expectedMem, res.Usage.MemoryBytes)
		})
	}
}

func TestRunawayLoopEnforcesExecutionLimitWithinBasicBlock(t *testing.T) {
	scripts := []struct {
		name   string
		source string
	}{
		{
			name:   "while_true",
			source: `local x = 0; while true do x = x + 1 end`,
		},
		{
			name:   "for_loop",
			source: `local s = 0; for i = 1, 100000000 do s = s + i end; return s`,
		},
		{
			name:   "recursive_tail_call",
			source: `local function loop(n) return loop(n + 1) end; return loop(0)`,
		},
	}

	const limit uint64 = 500
	for _, tc := range scripts {
		t.Run(tc.name, func(t *testing.T) {
			chunk, err := luascript.Compile(tc.name, []byte(tc.source), luascript.CompileOptions{})
			require.NoError(t, err)
			vm, err := luascript.NewVM(luascript.VMOptions{
				Limits: luascript.Limits{
					MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
					MaxExecutionUnits: limit,
					MaxMemoryBytes:    luascript.DefaultMaxMemoryBytes,
				},
			})
			require.NoError(t, err)
			res, err := vm.Eval(chunk, luascript.CallOptions{})
			require.ErrorIs(t, err, luascript.ErrExecutionLimitExceeded)
			assert.Equal(t, limit, res.Usage.ExecutionUnits)
		})
	}
}

func TestDeepRecursionEnforcesFrameMemoryLimit(t *testing.T) {
	chunk, err := luascript.Compile("deep_rec", []byte(`
local function dive(n)
  if n == 0 then return 0 end
  return 1 + dive(n - 1)
end
return dive(500)
`), luascript.CompileOptions{})
	require.NoError(t, err)

	const memLimit uint64 = 16 * 1024
	vm, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.Limits{
			MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
			MaxExecutionUnits: 1_000_000,
			MaxMemoryBytes:    memLimit,
		},
	})
	require.NoError(t, err)

	res, err := vm.Eval(chunk, luascript.CallOptions{})
	require.ErrorIs(t, err, luascript.ErrMemoryLimitExceeded)
	assert.LessOrEqual(t, res.Usage.MemoryBytes, memLimit)
}

func TestExecutionUnitsLibraryCallsRegression(t *testing.T) {
	cases := []struct {
		name          string
		source        string
		expectedUnits uint64
	}{
		{
			name:          "pure_lua_loop",
			source:        `local s = 0 for i = 1, 100 do s = s + i end return s`,
			expectedUnits: 208,
		},
		{
			name:          "lua_function_calls",
			source:        `local function f(x) return x + 1 end local s = 0 for i = 1, 100 do s = s + f(i) end return s`,
			expectedUnits: 809,
		},
		{
			name:          "math_ceil",
			source:        `local s = 0 for i = 1, 100 do s = s + math.ceil(i) end return s`,
			expectedUnits: 1035,
		},
		{
			name:          "math_abs",
			source:        `local s = 0 for i = 1, 100 do s = s + math.abs(i) end return s`,
			expectedUnits: 1035,
		},
		{
			name:          "math_max",
			source:        `local s = 0 for i = 1, 100 do s = s + math.max(i, 1) end return s`,
			expectedUnits: 1036,
		},
		{
			name:          "math_floor",
			source:        `local s = 0 for i = 1, 100 do s = s + math.floor(i) end return s`,
			expectedUnits: 1035,
		},
		{
			name:          "math_floor_local",
			source:        `local f = math.floor local s = 0 for i = 1, 100 do s = s + f(i) end return s`,
			expectedUnits: 540,
		},
		{
			name:          "string_format",
			source:        `local n = 0 for i = 1, 100 do n = n + #string.format("%d", i) end return n`,
			expectedUnits: 1336,
		},
		{
			name:          "pcall_loop",
			source:        `local function f(x) return x end local s = 0 for i = 1, 100 do local _, v = pcall(f, i) s = s + v end return s`,
			expectedUnits: 1136,
		},
		{
			name:          "table_insert",
			source:        `local t = {} for i = 1, 100 do table.insert(t, i) end return #t`,
			expectedUnits: 966,
		},
		{
			name:          "select_count",
			source:        `local s = 0 for i = 1, 100 do s = s + select("#", i, i + 1, i + 2) end return s`,
			expectedUnits: 938,
		},
		{
			name:          "ipairs_iteration",
			source:        `local t = {} for i = 1, 100 do t[i] = i end local s = 0 for _, v in ipairs(t) do s = s + v end return s`,
			expectedUnits: 1385,
		},
	}

	limits := luascript.Limits{
		MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
		MaxExecutionUnits: 10_000_000,
		MaxMemoryBytes:    luascript.DefaultMaxMemoryBytes,
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			chunk, err := luascript.Compile(tc.name, []byte(tc.source), luascript.CompileOptions{})
			require.NoError(t, err)

			checkedVM, err := luascript.NewVM(luascript.VMOptions{
				Limits:            limits,
				UncheckedBytecode: false,
			})
			require.NoError(t, err)
			checkedRes, err := checkedVM.Eval(chunk, luascript.CallOptions{})
			require.NoError(t, err)

			uncheckedVM, err := luascript.NewVM(luascript.VMOptions{
				Limits:            limits,
				UncheckedBytecode: true,
			})
			require.NoError(t, err)
			uncheckedRes, err := uncheckedVM.Eval(chunk, luascript.CallOptions{})
			require.NoError(t, err)

			assert.Equal(t, checkedRes.Usage.ExecutionUnits, uncheckedRes.Usage.ExecutionUnits)
			assert.Equal(t, tc.expectedUnits, checkedRes.Usage.ExecutionUnits)
		})
	}
}

func TestCancelBeforeComparisonError(t *testing.T) {
	scripts := []struct {
		name   string
		source string
	}{
		{
			name:   "lt",
			source: `local x = {} cancel_now() if x < 0 then return 1 end return 2`,
		},
		{
			name:   "le",
			source: `local x = {} cancel_now() if x <= 0 then return 1 end return 2`,
		},
	}
	for _, script := range scripts {
		for _, unchecked := range []bool{false, true} {
			mode := "checked"
			if unchecked {
				mode = "unchecked"
			}
			t.Run(script.name+"_"+mode, func(t *testing.T) {
				chunk, err := luascript.Compile(script.name, []byte(script.source), luascript.CompileOptions{})
				require.NoError(t, err)

				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()

				vm, err := luascript.NewVM(luascript.VMOptions{
					UncheckedBytecode: unchecked,
				})
				require.NoError(t, err)

				_, err = vm.Eval(chunk, luascript.CallOptions{
					Context: ctx,
					Globals: map[string]luascript.Value{
						"cancel_now": luascript.Func("cancel_now", func(_ *luascript.HostCall) ([]luascript.Value, error) {
							cancel()
							return nil, nil
						}),
					},
				})
				require.ErrorIs(t, err, luascript.ErrCanceled)
			})
		}
	}
}

func TestResumableCallFrameOOMMatchesEvalUnits(t *testing.T) {
	// Keep the returned string live in a local so memory stays charged after
	// prepare() releases its own GoCont frame, leaving just enough room for
	// prepare() to return while f(1)'s GoCont frame allocation triggers OOM.
	targetChunk, err := luascript.Compile("oom_call", []byte(`local f = math.abs; local s = prepare(); return f(1), #s`), luascript.CompileOptions{})
	require.NoError(t, err)
	controlChunk, err := luascript.Compile("oom_control", []byte(`local f = math.abs; local s = prepare(); return 1, #s`), luascript.CompileOptions{})
	require.NoError(t, err)

	limits := luascript.Limits{
		MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
		MaxExecutionUnits: 1_000_000,
		MaxMemoryBytes:    131072,
	}

	makeCallOpts := func(padLen int) luascript.CallOptions {
		return luascript.CallOptions{
			Globals: map[string]luascript.Value{
				"prepare": luascript.Func("prepare", func(_ *luascript.HostCall) ([]luascript.Value, error) {
					return []luascript.Value{luascript.String(strings.Repeat("x", padLen))}, nil
				}),
			},
		}
	}

	// Binary search the exact string length where controlChunk succeeds
	// (prepare() finishes and releases its frame) while targetChunk hits OOM
	// specifically when allocating f(1)'s call frame.
	low, high := 100000, int(limits.MaxMemoryBytes)
	padLen := -1
	for low <= high {
		mid := (low + high) / 2
		controlVM, vmErr := luascript.NewVM(luascript.VMOptions{Limits: limits})
		require.NoError(t, vmErr)
		_, controlErr := controlVM.Eval(controlChunk, makeCallOpts(mid))
		if controlErr == nil {
			padLen = mid
			low = mid + 1
		} else {
			high = mid - 1
		}
	}
	require.Positive(t, padLen)

	controlVM, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
	require.NoError(t, err)
	_, controlErr := controlVM.Eval(controlChunk, makeCallOpts(padLen))
	require.NoError(t, controlErr, "prepare() must succeed at padLen=%d", padLen)

	for _, unchecked := range []bool{false, true} {
		mode := "checked"
		if unchecked {
			mode = "unchecked"
		}
		t.Run(mode, func(t *testing.T) {
			evalVM, err := luascript.NewVM(luascript.VMOptions{Limits: limits, UncheckedBytecode: unchecked})
			require.NoError(t, err)
			evalTightRes, evalTightErr := evalVM.Eval(targetChunk, makeCallOpts(padLen))
			require.ErrorIs(t, evalTightErr, luascript.ErrMemoryLimitExceeded)

			resumableVM, err := luascript.NewVM(luascript.VMOptions{Limits: limits, UncheckedBytecode: unchecked})
			require.NoError(t, err)
			resumableRes, _, resumableErr := resumableVM.StartEval(targetChunk, makeCallOpts(padLen))
			require.ErrorIs(t, resumableErr, luascript.ErrMemoryLimitExceeded)
			assert.Equal(t, evalTightRes.Usage.ExecutionUnits, resumableRes.Usage.ExecutionUnits)
		})
	}
}
