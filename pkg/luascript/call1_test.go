package luascript_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

func TestVMCall1ReturnShapes(t *testing.T) {
	vmInstance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	tests := []struct {
		name   string
		source string
		args   []luascript.Value
		check  func(t *testing.T, val luascript.Value)
	}{
		{
			name:   "zero_returns",
			source: `return function() end`,
			check: func(t *testing.T, val luascript.Value) {
				assert.Equal(t, luascript.KindNil, val.Kind())
				assert.True(t, val.IsNil())
			},
		},
		{
			name:   "nil_return",
			source: `return function() return nil end`,
			check: func(t *testing.T, val luascript.Value) {
				assert.Equal(t, luascript.KindNil, val.Kind())
			},
		},
		{
			name:   "bool_return",
			source: `return function(x) return x > 0 end`,
			args:   []luascript.Value{luascript.Int(5)},
			check: func(t *testing.T, val luascript.Value) {
				b, ok := val.AsBool()
				require.True(t, ok)
				assert.True(t, b)
			},
		},
		{
			name:   "int_return",
			source: `return function(a, b) return a + b end`,
			args:   []luascript.Value{luascript.Int(19), luascript.Int(23)},
			check: func(t *testing.T, val luascript.Value) {
				n, ok := val.AsInt()
				require.True(t, ok)
				assert.Equal(t, int64(42), n)
			},
		},
		{
			name:   "float_return",
			source: `return function(x) return x + 0.5 end`,
			args:   []luascript.Value{luascript.Float(2.0)},
			check: func(t *testing.T, val luascript.Value) {
				f, ok := val.AsFloat()
				require.True(t, ok)
				assert.InDelta(t, 2.5, f, 1e-12)
			},
		},
		{
			name:   "string_return",
			source: `return function(name) return "hi " .. name end`,
			args:   []luascript.Value{luascript.String("lua")},
			check: func(t *testing.T, val luascript.Value) {
				s, ok := val.AsString()
				require.True(t, ok)
				assert.Equal(t, "hi lua", s)
			},
		},
		{
			name:   "table_return",
			source: `return function(k, v) return { [k] = v } end`,
			args:   []luascript.Value{luascript.String("score"), luascript.Int(99)},
			check: func(t *testing.T, val luascript.Value) {
				tbl, ok := val.AsTable()
				require.True(t, ok)
				score, ok := tbl["score"].AsInt()
				require.True(t, ok)
				assert.Equal(t, int64(99), score)
			},
		},
		{
			name:   "multi_return_takes_first",
			source: `return function(a, b) return a * 10, b * 20, "extra" end`,
			args:   []luascript.Value{luascript.Int(3), luascript.Int(4)},
			check: func(t *testing.T, val luascript.Value) {
				n, ok := val.AsInt()
				require.True(t, ok)
				assert.Equal(t, int64(30), n)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			chunk, compileErr := luascript.Compile(tc.name+".lua", []byte(tc.source), luascript.CompileOptions{})
			require.NoError(t, compileErr)

			val, callErr := vmInstance.Call1(chunk, luascript.CallOptions{}, tc.args...)
			require.NoError(t, callErr)
			tc.check(t, val)
		})
	}
}

func TestVMCall1DetachesPooledHandleReturn(t *testing.T) {
	type box struct{ id int }
	handleType, err := luascript.NewHandleType("Box", luascript.HandleTypeOptions{})
	require.NoError(t, err)

	vmInstance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	chunk, err := luascript.Compile("echo_handle.lua", []byte(`return function(h) return h end`), luascript.CompileOptions{})
	require.NoError(t, err)

	first := &box{id: 1}
	second := &box{id: 2}

	returned1, err := vmInstance.Call1(chunk, luascript.CallOptions{}, vmInstance.NewHandle(handleType, first))
	require.NoError(t, err)

	returned2, err := vmInstance.Call1(chunk, luascript.CallOptions{}, vmInstance.NewHandle(handleType, second))
	require.NoError(t, err)

	got1, ok := returned1.AsHandle()
	require.True(t, ok)
	assert.Same(t, first, got1.Value)

	got2, ok := returned2.AsHandle()
	require.True(t, ok)
	assert.Same(t, second, got2.Value)
}

func TestVMCall1ErrorsQuotasAndPanics(t *testing.T) {
	vmInstance, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.Limits{
			MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
			MaxExecutionUnits: 500,
			MaxMemoryBytes:    64 * 1024,
		},
	})
	require.NoError(t, err)

	t.Run("nil_chunk", func(t *testing.T) {
		val, callErr := vmInstance.Call1(nil, luascript.CallOptions{})
		assert.True(t, val.IsNil())
		require.ErrorIs(t, callErr, luascript.ErrNilChunk)
	})

	t.Run("not_callable", func(t *testing.T) {
		chunk, compileErr := luascript.Compile("not_fn.lua", []byte(`return 123`), luascript.CompileOptions{})
		require.NoError(t, compileErr)
		val, callErr := vmInstance.Call1(chunk, luascript.CallOptions{})
		assert.True(t, val.IsNil())
		require.ErrorIs(t, callErr, luascript.ErrNotCallable)
	})

	t.Run("lua_runtime_error", func(t *testing.T) {
		chunk, compileErr := luascript.Compile("err.lua", []byte(`return function() error("boom") end`), luascript.CompileOptions{})
		require.NoError(t, compileErr)
		val, callErr := vmInstance.Call1(chunk, luascript.CallOptions{})
		assert.True(t, val.IsNil())
		var rtErr *luascript.RuntimeError
		require.ErrorAs(t, callErr, &rtErr)
		assert.Contains(t, rtErr.Message, "boom")
	})

	t.Run("execution_limit", func(t *testing.T) {
		chunk, compileErr := luascript.Compile("loop.lua", []byte(`return function() while true do end end`), luascript.CompileOptions{})
		require.NoError(t, compileErr)
		val, callErr := vmInstance.Call1(chunk, luascript.CallOptions{})
		assert.True(t, val.IsNil())
		require.ErrorIs(t, callErr, luascript.ErrExecutionLimitExceeded)
	})

	t.Run("memory_limit", func(t *testing.T) {
		tightVM, vmErr := luascript.NewVM(luascript.VMOptions{
			Limits: luascript.Limits{
				MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
				MaxExecutionUnits: 100_000,
				MaxMemoryBytes:    4096,
			},
		})
		require.NoError(t, vmErr)
		chunk, compileErr := luascript.Compile("alloc.lua", []byte(`
			return function()
				local t = {}
				for i = 1, 1000 do
					t[i] = string.rep("x", 64)
				end
				return #t
			end
		`), luascript.CompileOptions{})
		require.NoError(t, compileErr)
		val, callErr := tightVM.Call1(chunk, luascript.CallOptions{})
		assert.True(t, val.IsNil())
		require.ErrorIs(t, callErr, luascript.ErrMemoryLimitExceeded)
	})

	t.Run("canceled_context", func(t *testing.T) {
		ctx, cancel := context.WithCancelCause(context.Background())
		cause := errors.New("stop now")
		cancel(cause)
		chunk, compileErr := luascript.Compile("ok.lua", []byte(`return function() return 1 end`), luascript.CompileOptions{})
		require.NoError(t, compileErr)
		val, callErr := vmInstance.Call1(chunk, luascript.CallOptions{Context: ctx})
		assert.True(t, val.IsNil())
		require.ErrorIs(t, callErr, luascript.ErrCanceled)
		require.ErrorIs(t, callErr, cause)
	})

	t.Run("host_panic_and_recovery", func(t *testing.T) {
		chunk, compileErr := luascript.Compile("panic.lua", []byte(`return function() return explode() end`), luascript.CompileOptions{})
		require.NoError(t, compileErr)
		val, callErr := vmInstance.Call1(chunk, luascript.CallOptions{
			Globals: map[string]luascript.Value{
				"explode": luascript.Func("explode", func(_ *luascript.HostCall) ([]luascript.Value, error) {
					panic("host boom")
				}),
			},
		})
		assert.True(t, val.IsNil())
		var panicErr *luascript.PanicError
		require.ErrorAs(t, callErr, &panicErr)
		assert.Equal(t, "host boom", panicErr.Value)

		// Subsequent Call1 on the same VM must succeed cleanly after panic.
		okChunk, compileErr := luascript.Compile("after_panic.lua", []byte(`return function(x) return x + 1 end`), luascript.CompileOptions{})
		require.NoError(t, compileErr)
		val, callErr = vmInstance.Call1(okChunk, luascript.CallOptions{}, luascript.Int(7))
		require.NoError(t, callErr)
		n, ok := val.AsInt()
		require.True(t, ok)
		assert.Equal(t, int64(8), n)
	})

	t.Run("strict_unsupported_return", func(t *testing.T) {
		strictVM, vmErr := luascript.NewStrictVM(luascript.VMOptions{})
		require.NoError(t, vmErr)
		chunk, compileErr := luascript.Compile("ret_fn.lua", []byte(`return function() return function() end end`), luascript.CompileOptions{})
		require.NoError(t, compileErr)
		val, callErr := strictVM.Call1(chunk, luascript.CallOptions{})
		assert.True(t, val.IsNil())
		require.ErrorIs(t, callErr, luascript.ErrUnsupportedValue)
	})

	t.Run("reentrant_and_suspended", func(t *testing.T) {
		reentVM, vmErr := luascript.NewVM(luascript.VMOptions{})
		require.NoError(t, vmErr)
		innerChunk, compileErr := luascript.Compile("inner.lua", []byte(`return function() return 1 end`), luascript.CompileOptions{})
		require.NoError(t, compileErr)
		outerChunk, compileErr := luascript.Compile("outer.lua", []byte(`return function() return reenter() end`), luascript.CompileOptions{})
		require.NoError(t, compileErr)

		var reenterErr error
		_, callErr := reentVM.Call1(outerChunk, luascript.CallOptions{
			Globals: map[string]luascript.Value{
				"reenter": luascript.Func("reenter", func(_ *luascript.HostCall) ([]luascript.Value, error) {
					_, reenterErr = reentVM.Call1(innerChunk, luascript.CallOptions{})
					return nil, nil
				}),
			},
		})
		require.NoError(t, callErr)
		var rtErr *luascript.RuntimeError
		require.ErrorAs(t, reenterErr, &rtErr)

		// Suspended VM rejects Call1 with ErrVMSuspended.
		suspVM, vmErr := luascript.NewVM(luascript.VMOptions{
			Limits: luascript.Limits{
				MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
				MaxExecutionUnits: 50,
				MaxMemoryBytes:    luascript.DefaultMaxMemoryBytes,
			},
		})
		require.NoError(t, vmErr)
		longChunk, compileErr := luascript.Compile("long.lua", []byte(`
			local s = 0
			for i = 1, 1000 do s = s + i end
			return s
		`), luascript.CompileOptions{})
		require.NoError(t, compileErr)
		_, suspended, startErr := suspVM.StartEval(longChunk, luascript.CallOptions{})
		require.NoError(t, startErr)
		require.NotNil(t, suspended)
		defer suspended.Discard()

		val, callErr := suspVM.Call1(innerChunk, luascript.CallOptions{})
		assert.True(t, val.IsNil())
		require.ErrorIs(t, callErr, luascript.ErrVMSuspended)
	})
}

func TestVMCall1IsolationAndDeterminism(t *testing.T) {
	vmInstance, err := luascript.NewVM(luascript.VMOptions{UncheckedBytecode: true})
	require.NoError(t, err)

	mutateGlobalChunk, err := luascript.Compile("mutate.lua", []byte(`
		return function()
			local prev = leaked_global
			leaked_global = "dirty"
			return prev
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	for range 5 {
		val, callErr := vmInstance.Call1(mutateGlobalChunk, luascript.CallOptions{})
		require.NoError(t, callErr)
		assert.True(t, val.IsNil(), "global mutations must not leak across Call1 invocations")
	}

	// Deterministic PRNG replay across consecutive Call1 calls.
	randChunk, err := luascript.Compile("rand.lua", []byte(`
		return function()
			return math.random(1, 1000000)
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	firstRand, err := vmInstance.Call1(randChunk, luascript.CallOptions{RandomSeed: 12345})
	require.NoError(t, err)
	for range 5 {
		nextRand, callErr := vmInstance.Call1(randChunk, luascript.CallOptions{RandomSeed: 12345})
		require.NoError(t, callErr)
		assert.Equal(t, firstRand, nextRand)
	}

	// Interleaved error -> Call1 -> Call must preserve full isolation.
	failChunk, err := luascript.Compile("fail.lua", []byte(`
		return function()
			leaked_after_err = true
			error("fail")
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)
	_, err = vmInstance.Call1(failChunk, luascript.CallOptions{})
	require.Error(t, err)

	checkChunk, err := luascript.Compile("check.lua", []byte(`
		return function()
			return leaked_after_err == nil
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)
	val, err := vmInstance.Call1(checkChunk, luascript.CallOptions{})
	require.NoError(t, err)
	b, ok := val.AsBool()
	require.True(t, ok)
	assert.True(t, b)
}

func TestVMCall1ZeroAllocs(t *testing.T) {
	vmInstance, err := luascript.NewVM(luascript.VMOptions{
		Limits:            luascript.DefaultLimits(),
		UncheckedBytecode: true,
	})
	require.NoError(t, err)

	chunk, err := luascript.Compile("zero_alloc_call1.lua", []byte(`
		return function(ctx, args)
			if ctx.hp < args.threshold then
				return "low"
			end
			return "ok"
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	pinnedCtx, err := vmInstance.Pin(luascript.FrozenTable(map[string]luascript.Value{
		"hp": luascript.Int(80),
	}))
	require.NoError(t, err)
	pinnedArgs, err := vmInstance.Pin(luascript.FrozenTable(map[string]luascript.Value{
		"threshold": luascript.Int(50),
	}))
	require.NoError(t, err)

	args := [2]luascript.Value{pinnedCtx, pinnedArgs}
	// Warm up pooled runtime structures.
	val, err := vmInstance.Call1(chunk, luascript.CallOptions{}, args[:]...)
	require.NoError(t, err)
	s, ok := val.AsString()
	require.True(t, ok)
	assert.Equal(t, "ok", s)

	allocs := testing.AllocsPerRun(200, func() {
		v, callErr := vmInstance.Call1(chunk, luascript.CallOptions{}, args[:]...)
		if callErr != nil || v.Kind() != luascript.KindString {
			t.Fatalf("unexpected result: val=%v err=%v", v, callErr)
		}
	})
	assert.Zero(t, allocs, "VM.Call1 with pinned args and scalar return must allocate 0 objects")
}
