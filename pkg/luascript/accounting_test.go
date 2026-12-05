package luascript_test

import (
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
