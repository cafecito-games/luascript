package luascript_test

import (
	"context"
	"errors"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

func TestContextPreCanceledEvalAndCall(t *testing.T) {
	evalChunk, err := luascript.Compile("eval.lua", []byte(`return 1 + 2`), luascript.CompileOptions{})
	require.NoError(t, err)
	callChunk, err := luascript.Compile("call.lua", []byte(`return function(x) return x + 1 end`), luascript.CompileOptions{})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	t.Run("canceled before eval", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		result, evalErr := vm.Eval(evalChunk, luascript.CallOptions{Context: ctx})
		require.ErrorIs(t, evalErr, luascript.ErrCanceled)
		require.ErrorIs(t, evalErr, context.Canceled)
		assert.Equal(t, luascript.Usage{}, result.Usage)
	})

	t.Run("deadline exceeded before call", func(t *testing.T) {
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()

		result, callErr := vm.Call(callChunk, luascript.CallOptions{Context: ctx}, luascript.Int(41))
		require.ErrorIs(t, callErr, luascript.ErrCanceled)
		require.ErrorIs(t, callErr, context.DeadlineExceeded)
		assert.Equal(t, luascript.Usage{}, result.Usage)
	})

	t.Run("custom cancel cause preserved", func(t *testing.T) {
		customCause := errors.New("server shutting down")
		ctx, cancel := context.WithCancelCause(context.Background())
		cancel(customCause)

		result, evalErr := vm.Eval(evalChunk, luascript.CallOptions{Context: ctx})
		require.ErrorIs(t, evalErr, luascript.ErrCanceled)
		require.ErrorIs(t, evalErr, customCause)
		assert.Equal(t, luascript.Usage{}, result.Usage)
	})
}

func TestContextDeadlineCancelsTightLuaLoop(t *testing.T) {
	chunk, err := luascript.Compile("loop.lua", []byte(`
		local total = 0
		while true do
			total = total + 1
		end
		return total
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.Limits{
			MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
			MaxExecutionUnits: 1 << 40,
			MaxMemoryBytes:    luascript.DefaultMaxMemoryBytes,
		},
	})
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	result, evalErr := vm.Eval(chunk, luascript.CallOptions{Context: ctx})
	require.ErrorIs(t, evalErr, luascript.ErrCanceled)
	require.ErrorIs(t, evalErr, context.DeadlineExceeded)
	require.NotErrorIs(t, evalErr, luascript.ErrExecutionLimitExceeded)
	assert.Positive(t, result.Usage.ExecutionUnits)
}

func TestContextCancelCauseDuringLoop(t *testing.T) {
	chunk, err := luascript.Compile("for_loop.lua", []byte(`
		local sum = 0
		for i = 1, 1000000000 do
			sum = sum + i
		end
		return sum
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.Limits{
			MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
			MaxExecutionUnits: 1 << 40,
			MaxMemoryBytes:    luascript.DefaultMaxMemoryBytes,
		},
	})
	require.NoError(t, err)

	customCause := errors.New("tick budget expired")
	ctx, cancel := context.WithCancelCause(context.Background())
	go func() {
		time.Sleep(15 * time.Millisecond)
		cancel(customCause)
	}()

	result, evalErr := vm.Eval(chunk, luascript.CallOptions{Context: ctx})
	require.ErrorIs(t, evalErr, luascript.ErrCanceled)
	require.ErrorIs(t, evalErr, customCause)
	assert.Positive(t, result.Usage.ExecutionUnits)
}

func TestContextCancellationNotCatchableByPcallOrXpcall(t *testing.T) {
	vm, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.Limits{
			MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
			MaxExecutionUnits: 1 << 40,
			MaxMemoryBytes:    luascript.DefaultMaxMemoryBytes,
		},
	})
	require.NoError(t, err)

	t.Run("pcall cannot catch loop cancellation", func(t *testing.T) {
		chunk, compileErr := luascript.Compile("pcall_loop.lua", []byte(`
			local ok, err = pcall(function()
				while true do end
			end)
			return ok, err
		`), luascript.CompileOptions{})
		require.NoError(t, compileErr)

		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()

		result, evalErr := vm.Eval(chunk, luascript.CallOptions{Context: ctx})
		require.ErrorIs(t, evalErr, luascript.ErrCanceled)
		require.ErrorIs(t, evalErr, context.DeadlineExceeded)
		assert.Positive(t, result.Usage.ExecutionUnits)
	})

	t.Run("xpcall cannot catch loop cancellation", func(t *testing.T) {
		chunk, compileErr := luascript.Compile("xpcall_loop.lua", []byte(`
			local handlerRan = false
			local ok = xpcall(function()
				while true do end
			end, function(e)
				handlerRan = true
				return e
			end)
			return ok, handlerRan
		`), luascript.CompileOptions{})
		require.NoError(t, compileErr)

		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()

		result, evalErr := vm.Eval(chunk, luascript.CallOptions{Context: ctx})
		require.ErrorIs(t, evalErr, luascript.ErrCanceled)
		require.ErrorIs(t, evalErr, context.DeadlineExceeded)
		assert.Positive(t, result.Usage.ExecutionUnits)
	})
}

func TestContextBlockingHostCallbackAndPcall(t *testing.T) {
	chunk, err := luascript.Compile("host_wait.lua", []byte(`
		local ok, err = pcall(wait_for_event)
		return ok, err
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	var retainedCall *luascript.HostCall
	var sawDeadline bool
	waitFunc := luascript.Func("wait_for_event", func(call *luascript.HostCall) ([]luascript.Value, error) {
		retainedCall = call
		call.ChargeExecution(25)
		call.ChargeMemory(128)
		ctx := call.Context()
		_, sawDeadline = ctx.Deadline()
		<-ctx.Done()
		return nil, ctx.Err()
	})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	result, evalErr := vm.Eval(chunk, luascript.CallOptions{
		Context: ctx,
		Globals: map[string]luascript.Value{
			"wait_for_event": waitFunc,
		},
	})
	require.ErrorIs(t, evalErr, luascript.ErrCanceled)
	require.ErrorIs(t, evalErr, context.DeadlineExceeded)
	assert.True(t, sawDeadline)
	assert.GreaterOrEqual(t, result.Usage.ExecutionUnits, uint64(25))
	assert.GreaterOrEqual(t, result.Usage.MemoryBytes, uint64(128))

	// Expired HostCall returns context.Background() and nil HostCall is safe.
	require.NotNil(t, retainedCall)
	assert.Equal(t, context.Background(), retainedCall.Context())
	var nilCall *luascript.HostCall
	assert.Equal(t, context.Background(), nilCall.Context())
}

func TestContextCancellationSkipsToBeClosedMetamethod(t *testing.T) {
	chunk, err := luascript.Compile("tbc_cancel.lua", []byte(`
		local guard <close> = setmetatable({}, {
			__close = function()
				mark_closed()
			end,
		})
		while true do end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.Limits{
			MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
			MaxExecutionUnits: 1 << 40,
			MaxMemoryBytes:    luascript.DefaultMaxMemoryBytes,
		},
	})
	require.NoError(t, err)

	closed := false
	markClosed := luascript.Func("mark_closed", func(_ *luascript.HostCall) ([]luascript.Value, error) {
		closed = true
		return nil, nil
	})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	_, evalErr := vm.Eval(chunk, luascript.CallOptions{
		Context: ctx,
		Globals: map[string]luascript.Value{
			"mark_closed": markClosed,
		},
	})
	require.ErrorIs(t, evalErr, luascript.ErrCanceled)
	assert.False(t, closed, "__close metamethod must not run after cancellation")
}

func TestContextPooledVMReuseAndNoGoroutineLeaks(t *testing.T) {
	loopChunk, err := luascript.Compile("loop.lua", []byte(`while true do end`), luascript.CompileOptions{})
	require.NoError(t, err)
	fastChunk, err := luascript.Compile("fast.lua", []byte(`
		local sum = 0
		for i = 1, 100 do
			sum = sum + i
		end
		return sum
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.Limits{
			MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
			MaxExecutionUnits: 1 << 30,
			MaxMemoryBytes:    luascript.DefaultMaxMemoryBytes,
		},
	})
	require.NoError(t, err)

	// Warm up runtime/goroutines before measuring baseline.
	_, err = vm.Eval(fastChunk, luascript.CallOptions{})
	require.NoError(t, err)
	runtime.GC()
	baselineGoroutines := runtime.NumGoroutine()

	// Cancel a call, then reuse the same VM cleanly.
	ctx1, cancel1 := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel1()
	_, err = vm.Eval(loopChunk, luascript.CallOptions{Context: ctx1})
	require.ErrorIs(t, err, luascript.ErrCanceled)

	res, err := vm.Eval(fastChunk, luascript.CallOptions{Context: context.Background()})
	require.NoError(t, err)
	val, ok := res.First().AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(5050), val)

	// Stress concurrent cancellation racing with call completion to ensure no stale flag leakage.
	for range 200 {
		ctx, cancel := context.WithCancel(context.Background())
		go cancel()
		_, _ = vm.Eval(fastChunk, luascript.CallOptions{Context: ctx})
		cancel()

		// Immediately follow with an uncanceled call on the same VM.
		cleanRes, cleanErr := vm.Eval(fastChunk, luascript.CallOptions{Context: context.Background()})
		require.NoError(t, cleanErr)
		cleanVal, cleanOK := cleanRes.First().AsInt()
		require.True(t, cleanOK)
		assert.Equal(t, int64(5050), cleanVal)
	}

	// Allow short-lived test cancel goroutines to finish.
	assert.Eventually(t, func() bool {
		return runtime.NumGoroutine() <= baselineGoroutines+2
	}, time.Second, 10*time.Millisecond, "expected no leaked goroutines after canceled calls")
}
