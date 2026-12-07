package luascript_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

func TestVMCallStatelessParityWithStartCall(t *testing.T) {
	chunks := []struct {
		name   string
		source string
		args   []luascript.Value
	}{
		{
			name:   "ZeroGlobalArithmetic",
			source: `return function(a, b) return a + b, a * b end`,
			args:   []luascript.Value{luascript.Int(6), luascript.Int(7)},
		},
		{
			name:   "ZeroGlobalVarargs",
			source: `return function(...) local a, b, c = ... return c, b, a end`,
			args:   []luascript.Value{luascript.Int(1), luascript.String("two"), luascript.Bool(true)},
		},
		{
			name:   "GlobalMathAbsAndTableID",
			source: `return function(x) return math.abs(x), tostring({}) end`,
			args:   []luascript.Value{luascript.Int(-42)},
		},
		{
			name:   "GlobalWithNoArgs",
			source: `return function() return tostring(_G), tostring({}) end`,
			args:   nil,
		},
	}

	for _, unchecked := range []bool{false, true} {
		modeName := "Checked"
		if unchecked {
			modeName = "Unchecked"
		}
		t.Run(modeName, func(t *testing.T) {
			for _, testCase := range chunks {
				t.Run(testCase.name, func(t *testing.T) {
					chunk, err := luascript.Compile(testCase.name+".lua", []byte(testCase.source), luascript.CompileOptions{})
					require.NoError(t, err)

					callVM, err := luascript.NewVM(luascript.VMOptions{
						Limits:            luascript.DefaultLimits(),
						UncheckedBytecode: unchecked,
					})
					require.NoError(t, err)

					startCallVM, err := luascript.NewVM(luascript.VMOptions{
						Limits:            luascript.DefaultLimits(),
						UncheckedBytecode: unchecked,
					})
					require.NoError(t, err)

					for iteration := range 3 {
						callResult, callErr := callVM.Call(chunk, luascript.CallOptions{}, testCase.args...)
						require.NoError(t, callErr, "iteration %d", iteration)

						startResult, suspended, startErr := startCallVM.StartCall(chunk, luascript.CallOptions{}, testCase.args...)
						require.NoError(t, startErr, "iteration %d", iteration)
						require.Nil(t, suspended, "iteration %d", iteration)

						assert.Equal(t, startResult.Values, callResult.Values, "return values mismatch on iteration %d", iteration)
						assert.Equal(t, startResult.Usage, callResult.Usage, "usage mismatch on iteration %d", iteration)
					}
				})
			}
		})
	}
}

func TestVMCallStatelessIsolationAndGlobals(t *testing.T) {
	chunk, err := luascript.Compile("env_isolation.lua", []byte(`
		return function(value)
			local previous = leaked
			leaked = value
			return previous, customGlobal
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
	require.NoError(t, err)

	first, err := instance.Call(chunk, luascript.CallOptions{
		Globals: map[string]luascript.Value{
			"customGlobal": luascript.String("alpha"),
		},
	}, luascript.Int(10))
	require.NoError(t, err)
	require.Len(t, first.Values, 2)
	assert.True(t, first.Values[0].IsNil())
	firstGlobal, ok := first.Values[1].AsString()
	require.True(t, ok)
	assert.Equal(t, "alpha", firstGlobal)

	second, err := instance.Call(chunk, luascript.CallOptions{
		Globals: map[string]luascript.Value{
			"customGlobal": luascript.String("beta"),
		},
	}, luascript.Int(20))
	require.NoError(t, err)
	require.Len(t, second.Values, 2)
	assert.True(t, second.Values[0].IsNil(), "global write leaked across stateless calls")
	secondGlobal, ok := second.Values[1].AsString()
	require.True(t, ok)
	assert.Equal(t, "beta", secondGlobal)

	require.NoError(t, instance.Reset(luascript.Limits{}))

	third, err := instance.Call(chunk, luascript.CallOptions{}, luascript.Int(30))
	require.NoError(t, err)
	require.Len(t, third.Values, 2)
	assert.True(t, third.Values[0].IsNil())
	assert.True(t, third.Values[1].IsNil())
}

func TestVMCallStatelessTightLimitsFallback(t *testing.T) {
	chunk, err := luascript.Compile("tight_limits.lua", []byte(`return function(x) return x + 1 end`), luascript.CompileOptions{})
	require.NoError(t, err)

	t.Run("TightExecutionUnits", func(t *testing.T) {
		limits := luascript.DefaultLimits()
		limits.MaxExecutionUnits = 1
		instance, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
		require.NoError(t, err)

		_, callErr := instance.Call(chunk, luascript.CallOptions{}, luascript.Int(5))
		var limitErr *luascript.LimitError
		require.ErrorAs(t, callErr, &limitErr)
		assert.NotEmpty(t, limitErr.Traceback)
		assert.Equal(t, 1, limitErr.Line)
	})

	t.Run("TightMemoryBytes", func(t *testing.T) {
		limits := luascript.DefaultLimits()
		limits.MaxMemoryBytes = 128
		instance, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
		require.NoError(t, err)

		_, callErr := instance.Call(chunk, luascript.CallOptions{}, luascript.Int(5))
		var limitErr *luascript.LimitError
		require.ErrorAs(t, callErr, &limitErr)
	})
}

func TestVMCallStatelessProfileAndErrorParity(t *testing.T) {
	profileChunk, err := luascript.Compile("profile_stateless.lua", []byte(`
return function(x)
	return x + 1
end
`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
	require.NoError(t, err)

	profiled, err := instance.Call(profileChunk, luascript.CallOptions{Profile: true}, luascript.Int(10))
	require.NoError(t, err)
	profiledVal, ok := profiled.First().AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(11), profiledVal)
	assert.NotEmpty(t, profiled.Profile)

	errorChunk, err := luascript.Compile("error_stateless.lua", []byte(`
return function(x)
	error("boom:" .. tostring(x))
end
`), luascript.CompileOptions{})
	require.NoError(t, err)

	callVM, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
	require.NoError(t, err)
	startCallVM, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
	require.NoError(t, err)

	_, callErr := callVM.Call(errorChunk, luascript.CallOptions{}, luascript.Int(99))
	_, _, startErr := startCallVM.StartCall(errorChunk, luascript.CallOptions{}, luascript.Int(99))

	var callRuntimeErr *luascript.RuntimeError
	var startRuntimeErr *luascript.RuntimeError
	require.ErrorAs(t, callErr, &callRuntimeErr)
	require.ErrorAs(t, startErr, &startRuntimeErr)
	assert.Equal(t, startRuntimeErr.Message, callRuntimeErr.Message)
	assert.Equal(t, startRuntimeErr.Traceback, callRuntimeErr.Traceback)
}

func TestVMCallNonStatelessChunksUseNormalPath(t *testing.T) {
	t.Run("ModuleSideEffectRunsEveryCall", func(t *testing.T) {
		chunk, err := luascript.Compile("side_effect.lua", []byte(`
			on_load()
			return function(x) return x + 1 end
		`), luascript.CompileOptions{})
		require.NoError(t, err)

		instance, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
		require.NoError(t, err)

		loadCount := 0
		onLoad := luascript.Func("on_load", func(*luascript.HostCall) ([]luascript.Value, error) {
			loadCount++
			return nil, nil
		})

		for range 3 {
			res, callErr := instance.Call(chunk, luascript.CallOptions{
				Globals: map[string]luascript.Value{"on_load": onLoad},
			}, luascript.Int(4))
			require.NoError(t, callErr)
			got, ok := res.First().AsInt()
			require.True(t, ok)
			assert.Equal(t, int64(5), got)
		}
		assert.Equal(t, 3, loadCount)
	})

	t.Run("ModuleMutableUpvalueIsFreshPerCall", func(t *testing.T) {
		chunk, err := luascript.Compile("mutable_upvalue.lua", []byte(`
			local counter = 0
			return function()
				counter = counter + 1
				return counter
			end
		`), luascript.CompileOptions{})
		require.NoError(t, err)

		instance, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
		require.NoError(t, err)

		for range 3 {
			res, callErr := instance.Call(chunk, luascript.CallOptions{})
			require.NoError(t, callErr)
			got, ok := res.First().AsInt()
			require.True(t, ok)
			assert.Equal(t, int64(1), got)
		}
	})

	t.Run("MultipleReturnWithSideEffect", func(t *testing.T) {
		chunk, err := luascript.Compile("multi_return.lua", []byte(`
			return function(x) return x end, on_extra()
		`), luascript.CompileOptions{})
		require.NoError(t, err)

		instance, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
		require.NoError(t, err)

		extraCalls := 0
		onExtra := luascript.Func("on_extra", func(*luascript.HostCall) ([]luascript.Value, error) {
			extraCalls++
			return []luascript.Value{luascript.Int(1)}, nil
		})

		res, callErr := instance.Call(chunk, luascript.CallOptions{
			Globals: map[string]luascript.Value{"on_extra": onExtra},
		}, luascript.Int(7))
		require.NoError(t, callErr)
		got, ok := res.First().AsInt()
		require.True(t, ok)
		assert.Equal(t, int64(7), got)
		assert.Equal(t, 1, extraCalls)
	})

	t.Run("NonCallableChunk", func(t *testing.T) {
		chunk, err := luascript.Compile("not_callable.lua", []byte(`return 123`), luascript.CompileOptions{})
		require.NoError(t, err)

		instance, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
		require.NoError(t, err)

		_, callErr := instance.Call(chunk, luascript.CallOptions{})
		assert.ErrorIs(t, callErr, luascript.ErrNotCallable)
	})
}
