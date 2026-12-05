package luascript_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

func TestVMOptionsDefaultIsChecked(t *testing.T) {
	var opts luascript.VMOptions
	require.False(t, opts.UncheckedBytecode)
}

func TestUncheckedBytecodeParity(t *testing.T) {
	scripts := []struct {
		name   string
		source string
		args   []luascript.Value
		isCall bool
	}{
		{
			name: "arithmetic_and_for_loop",
			source: `
				local sum = 0
				for i = 1, 200 do
					sum = sum + (i * 3 - i // 2) % 97
				end
				return sum
			`,
		},
		{
			name: "recursive_fibonacci",
			source: `
				local function fib(n)
					if n < 2 then return n end
					return fib(n - 1) + fib(n - 2)
				end
				return fib(10)
			`,
		},
		{
			name: "closures_and_upvalues",
			source: `
				local function make_counter(start)
					local n = start
					return function(step)
						n = n + step
						return n
					end
				end
				local c = make_counter(10)
				return c(5), c(7), c(-2)
			`,
		},
		{
			name: "tables_and_metatables",
			source: `
				local mt = {
					__add = function(a, b) return setmetatable({x = a.x + b.x, y = a.y + b.y}, getmetatable(a)) end,
					__eq = function(a, b) return a.x == b.x and a.y == b.y end,
				}
				local a = setmetatable({x = 3, y = 4}, mt)
				local b = setmetatable({x = 1, y = 2}, mt)
				local c = a + b
				return c.x, c.y, c == setmetatable({x = 4, y = 6}, mt)
			`,
		},
		{
			name: "varargs_and_select",
			source: `
				local function pack_sum(a, ...)
					local t = {...}
					local total = a
					for i = 1, #t do
						total = total + t[i]
					end
					return total, select('#', ...)
				end
				return pack_sum(10, 20, 30, 40)
			`,
		},
		{
			name: "to_be_closed_and_pcall",
			source: `
				local log = {}
				local ok, err = pcall(function()
					local x <close> = setmetatable({}, {
						__close = function() log[#log + 1] = "closed" end
					})
					log[#log + 1] = "body"
					error("boom")
				end)
				return ok, table.concat(log, ",")
			`,
		},
		{
			name:   "call_with_args",
			source: `return function(a, b) return a * b + 1, a - b end`,
			args:   []luascript.Value{luascript.Int(6), luascript.Int(7)},
			isCall: true,
		},
	}

	checkedVM, err := luascript.NewVM(luascript.VMOptions{
		UncheckedBytecode: false,
	})
	require.NoError(t, err)

	uncheckedVM, err := luascript.NewVM(luascript.VMOptions{
		UncheckedBytecode: true,
	})
	require.NoError(t, err)

	for _, tc := range scripts {
		t.Run(tc.name, func(t *testing.T) {
			chunk, err := luascript.Compile(tc.name+".lua", []byte(tc.source), luascript.CompileOptions{})
			require.NoError(t, err)

			var checkedRes, uncheckedRes luascript.EvalResult
			var checkedErr, uncheckedErr error
			if tc.isCall {
				checkedRes, checkedErr = checkedVM.Call(chunk, luascript.CallOptions{}, tc.args...)
				uncheckedRes, uncheckedErr = uncheckedVM.Call(chunk, luascript.CallOptions{}, tc.args...)
			} else {
				checkedRes, checkedErr = checkedVM.Eval(chunk, luascript.CallOptions{})
				uncheckedRes, uncheckedErr = uncheckedVM.Eval(chunk, luascript.CallOptions{})
			}

			require.NoError(t, checkedErr)
			require.NoError(t, uncheckedErr)
			require.Equal(t, checkedRes.Values, uncheckedRes.Values)
			require.Equal(t, checkedRes.Usage, uncheckedRes.Usage)
		})
	}
}

func TestUncheckedBytecodeQuotaParity(t *testing.T) {
	chunk, err := luascript.Compile("spin.lua", []byte(`while true do end`), luascript.CompileOptions{})
	require.NoError(t, err)

	limits := luascript.DefaultLimits()
	limits.MaxExecutionUnits = 500

	checkedVM, err := luascript.NewVM(luascript.VMOptions{Limits: limits, UncheckedBytecode: false})
	require.NoError(t, err)
	uncheckedVM, err := luascript.NewVM(luascript.VMOptions{Limits: limits, UncheckedBytecode: true})
	require.NoError(t, err)

	checkedRes, checkedErr := checkedVM.Eval(chunk, luascript.CallOptions{})
	uncheckedRes, uncheckedErr := uncheckedVM.Eval(chunk, luascript.CallOptions{})

	require.ErrorIs(t, checkedErr, luascript.ErrExecutionLimitExceeded)
	require.ErrorIs(t, uncheckedErr, luascript.ErrExecutionLimitExceeded)
	require.Equal(t, checkedRes.Usage, uncheckedRes.Usage)
}
