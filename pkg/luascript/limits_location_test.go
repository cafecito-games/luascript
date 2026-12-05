package luascript_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

func TestLimitErrorExecutionLoopLocation(t *testing.T) {
	source := strings.Join([]string{
		"local total = 0",
		"local function spin()",
		"	while true do",
		"		total = total + 1",
		"	end",
		"end",
		"spin()",
	}, "\n")

	chunk, err := luascript.Compile("script.lua", []byte(source), luascript.CompileOptions{})
	require.NoError(t, err)

	for _, unchecked := range []bool{false, true} {
		name := "checked"
		if unchecked {
			name = "unchecked"
		}
		t.Run(name, func(t *testing.T) {
			limits := luascript.DefaultLimits()
			limits.MaxExecutionUnits = 500
			instance, err := luascript.NewVM(luascript.VMOptions{
				Limits:            limits,
				UncheckedBytecode: unchecked,
			})
			require.NoError(t, err)

			_, evalErr := instance.Eval(chunk, luascript.CallOptions{})
			require.Error(t, evalErr)
			require.ErrorIs(t, evalErr, luascript.ErrExecutionLimitExceeded)

			var limitErr *luascript.LimitError
			require.ErrorAs(t, evalErr, &limitErr)
			assert.Equal(t, luascript.ErrExecutionLimitExceeded, limitErr.Err)
			assert.Equal(t, "script.lua", limitErr.ChunkName)
			assert.Equal(t, "spin", limitErr.Function)
			assert.True(t, limitErr.Line >= 3 && limitErr.Line <= 5, "expected line inside spin loop (3..5), got %d", limitErr.Line)
			assert.Contains(t, limitErr.Error(), "at script.lua:")
			assert.Contains(t, limitErr.Traceback, "in function spin")
			assert.Contains(t, limitErr.Traceback, "script.lua:7")
		})
	}
}

func TestLimitErrorMemoryBlowupLocation(t *testing.T) {
	source := strings.Join([]string{
		"local s = 'x'",
		"local function grow()",
		"	for i = 1, 30 do",
		"		s = s .. s",
		"	end",
		"end",
		"grow()",
	}, "\n")

	chunk, err := luascript.Compile("memory.lua", []byte(source), luascript.CompileOptions{})
	require.NoError(t, err)

	limits := luascript.DefaultLimits()
	limits.MaxMemoryBytes = 16 * 1024
	instance, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
	require.NoError(t, err)

	_, evalErr := instance.Eval(chunk, luascript.CallOptions{})
	require.Error(t, evalErr)
	require.ErrorIs(t, evalErr, luascript.ErrMemoryLimitExceeded)

	var limitErr *luascript.LimitError
	require.ErrorAs(t, evalErr, &limitErr)
	assert.Equal(t, luascript.ErrMemoryLimitExceeded, limitErr.Err)
	assert.Equal(t, "memory.lua", limitErr.ChunkName)
	assert.Equal(t, "grow", limitErr.Function)
	assert.Equal(t, 4, limitErr.Line)
	assert.Contains(t, limitErr.Error(), "at memory.lua:4")
	assert.Contains(t, limitErr.Traceback, "in function grow (file memory.lua:4)")
	assert.Contains(t, limitErr.Traceback, "memory.lua:7")
}

func TestLimitErrorTableAllocationLocation(t *testing.T) {
	source := strings.Join([]string{
		"local items = {}",
		"for i = 1, 10000 do",
		"	items[i] = { i, i + 1 }",
		"end",
		"return #items",
	}, "\n")

	chunk, err := luascript.Compile("tables.lua", []byte(source), luascript.CompileOptions{})
	require.NoError(t, err)

	limits := luascript.DefaultLimits()
	limits.MaxMemoryBytes = 16 * 1024
	instance, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
	require.NoError(t, err)

	_, evalErr := instance.Eval(chunk, luascript.CallOptions{})
	require.Error(t, evalErr)
	require.ErrorIs(t, evalErr, luascript.ErrMemoryLimitExceeded)

	var limitErr *luascript.LimitError
	require.ErrorAs(t, evalErr, &limitErr)
	assert.Equal(t, "tables.lua", limitErr.ChunkName)
	assert.Equal(t, 3, limitErr.Line)
}

func TestLimitErrorNestedTraceback(t *testing.T) {
	source := strings.Join([]string{
		"local function inner()",
		"	local n = 0",
		"	for i = 1, 100000 do",
		"		n = n + i",
		"	end",
		"	return n",
		"end",
		"local function outer()",
		"	local res = inner()",
		"	return res",
		"end",
		"local res = outer()",
		"return res",
	}, "\n")

	chunk, err := luascript.Compile("nested.lua", []byte(source), luascript.CompileOptions{})
	require.NoError(t, err)

	limits := luascript.DefaultLimits()
	limits.MaxExecutionUnits = 400
	instance, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
	require.NoError(t, err)

	_, evalErr := instance.Eval(chunk, luascript.CallOptions{})
	require.Error(t, evalErr)
	require.ErrorIs(t, evalErr, luascript.ErrExecutionLimitExceeded)

	var limitErr *luascript.LimitError
	require.ErrorAs(t, evalErr, &limitErr)
	assert.Equal(t, "nested.lua", limitErr.ChunkName)
	assert.Equal(t, "inner", limitErr.Function)
	assert.True(t, limitErr.Line >= 3 && limitErr.Line <= 5, "expected line inside inner loop (3..5), got %d", limitErr.Line)
	assert.Contains(t, limitErr.Traceback, "in function inner")
	assert.Contains(t, limitErr.Traceback, "in function outer")
	assert.Contains(t, limitErr.Traceback, "nested.lua:12")
}

func TestLimitErrorHostCallbackLocation(t *testing.T) {
	source := strings.Join([]string{
		"local function call_host()",
		"	local a = 1",
		"	local res = burn(a)",
		"	return res",
		"end",
		"local res = call_host()",
		"return res",
	}, "\n")

	chunk, err := luascript.Compile("host.lua", []byte(source), luascript.CompileOptions{})
	require.NoError(t, err)

	t.Run("execution_limit", func(t *testing.T) {
		limits := luascript.DefaultLimits()
		limits.MaxExecutionUnits = 500
		instance, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
		require.NoError(t, err)

		burn := luascript.Func("burn", func(call *luascript.HostCall) ([]luascript.Value, error) {
			call.ChargeExecution(10_000)
			return nil, nil
		})
		_, evalErr := instance.Eval(chunk, luascript.CallOptions{
			Globals: map[string]luascript.Value{"burn": burn},
		})
		require.Error(t, evalErr)
		require.ErrorIs(t, evalErr, luascript.ErrExecutionLimitExceeded)

		var limitErr *luascript.LimitError
		require.ErrorAs(t, evalErr, &limitErr)
		assert.Equal(t, "host.lua", limitErr.ChunkName)
		assert.Equal(t, "call_host", limitErr.Function)
		assert.Equal(t, 3, limitErr.Line)
		assert.Contains(t, limitErr.Traceback, "in function burn")
		assert.Contains(t, limitErr.Traceback, "in function call_host (file host.lua:3)")
	})

	t.Run("memory_limit", func(t *testing.T) {
		limits := luascript.DefaultLimits()
		limits.MaxMemoryBytes = 16 * 1024
		instance, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
		require.NoError(t, err)

		burn := luascript.Func("burn", func(call *luascript.HostCall) ([]luascript.Value, error) {
			call.ChargeMemory(64 * 1024)
			return nil, nil
		})
		_, evalErr := instance.Eval(chunk, luascript.CallOptions{
			Globals: map[string]luascript.Value{"burn": burn},
		})
		require.Error(t, evalErr)
		require.ErrorIs(t, evalErr, luascript.ErrMemoryLimitExceeded)

		var limitErr *luascript.LimitError
		require.ErrorAs(t, evalErr, &limitErr)
		assert.Equal(t, "host.lua", limitErr.ChunkName)
		assert.Equal(t, "call_host", limitErr.Function)
		assert.Equal(t, 3, limitErr.Line)
		assert.Contains(t, limitErr.Traceback, "in function burn")
	})
}
