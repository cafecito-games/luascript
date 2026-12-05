package luascript_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

func TestHostCallRenewAllowsMultiWindowWorkAndReportsCumulativeUsage(t *testing.T) {
	chunk, err := luascript.Compile("multi_window.lua", []byte(`
		local total = 0
		for round = 1, 3 do
			for i = 1, 250 do
				total = total + i
			end
			if round < 3 then
				next_tick()
			end
		end
		return total
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	limits := luascript.Limits{
		MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
		MaxExecutionUnits: 1_000,
		MaxMemoryBytes:    luascript.DefaultMaxMemoryBytes,
	}
	vm, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
	require.NoError(t, err)

	// Without renewal, 3 rounds exceed the 1,500-unit budget.
	noRenew := luascript.Func("next_tick", func(_ *luascript.HostCall) ([]luascript.Value, error) {
		return nil, nil
	})
	_, err = vm.Eval(chunk, luascript.CallOptions{
		Globals: map[string]luascript.Value{"next_tick": noRenew},
	})
	require.ErrorIs(t, err, luascript.ErrExecutionLimitExceeded)

	// With renewal between rounds, all 3 rounds succeed and Usage reports the full cumulative total.
	renewCalls := 0
	withRenew := luascript.Func("next_tick", func(call *luascript.HostCall) ([]luascript.Value, error) {
		renewCalls++
		call.Renew()
		return nil, nil
	})
	result, err := vm.Eval(chunk, luascript.CallOptions{
		Globals: map[string]luascript.Value{"next_tick": withRenew},
	})
	require.NoError(t, err)
	assert.Equal(t, 2, renewCalls)
	val, ok := result.First().AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(3*31375), val)
	assert.Greater(t, result.Usage.ExecutionUnits, limits.MaxExecutionUnits)
}

func TestHostCallRenewClampsFinalWindowOnLimitExceeded(t *testing.T) {
	chunk, err := luascript.Compile("renew_then_loop.lua", []byte(`
		local sum = 0
		for i = 1, 50 do
			sum = sum + i
		end
		renew_now()
		while true do
			sum = sum + 1
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	limits := luascript.Limits{
		MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
		MaxExecutionUnits: 1_000,
		MaxMemoryBytes:    luascript.DefaultMaxMemoryBytes,
	}
	vm, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
	require.NoError(t, err)

	renewFunc := luascript.Func("renew_now", func(call *luascript.HostCall) ([]luascript.Value, error) {
		call.ChargeExecution(200)
		call.Renew()
		return nil, nil
	})
	result, err := vm.Eval(chunk, luascript.CallOptions{
		Globals: map[string]luascript.Value{"renew_now": renewFunc},
	})
	require.ErrorIs(t, err, luascript.ErrExecutionLimitExceeded)
	// Final window is clamped to 1,000, plus the pre-renewal window (> 200 units).
	assert.Greater(t, result.Usage.ExecutionUnits, limits.MaxExecutionUnits+200)
	assert.Less(t, result.Usage.ExecutionUnits, 2*limits.MaxExecutionUnits)
}

func TestHostCallRenewMemoryAndReleaseAfterRenew(t *testing.T) {
	chunk, err := luascript.Compile("renew_mem.lua", []byte(`
		local function allocate_temp()
			local t = {}
			for i = 1, 40 do
				t[i] = i
			end
			return #t
		end
		local a = allocate_temp()
		renew_mem()
		local b = allocate_temp()
		return a + b
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.Limits{
			MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
			MaxExecutionUnits: luascript.DefaultMaxExecutionUnits,
			MaxMemoryBytes:    64 * 1024,
		},
	})
	require.NoError(t, err)

	renewMem := luascript.Func("renew_mem", func(call *luascript.HostCall) ([]luascript.Value, error) {
		call.ChargeMemory(16 * 1024)
		call.Renew()
		call.ChargeMemory(16 * 1024)
		return nil, nil
	})
	result, err := vm.Eval(chunk, luascript.CallOptions{
		Globals: map[string]luascript.Value{"renew_mem": renewMem},
	})
	require.NoError(t, err)
	val, ok := result.First().AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(80), val)
	assert.GreaterOrEqual(t, result.Usage.MemoryBytes, uint64(32*1024))
}

func TestHostCallRenewEdgeCasesAndResetIsolation(t *testing.T) {
	t.Run("nil and expired HostCall Renew are no-ops", func(t *testing.T) {
		var nilCall *luascript.HostCall
		assert.NotPanics(t, func() {
			nilCall.Renew()
		})

		chunk, err := luascript.Compile("capture_call.lua", []byte(`capture()`), luascript.CompileOptions{})
		require.NoError(t, err)
		vm, err := luascript.NewVM(luascript.VMOptions{})
		require.NoError(t, err)

		var retained *luascript.HostCall
		capture := luascript.Func("capture", func(call *luascript.HostCall) ([]luascript.Value, error) {
			retained = call
			return nil, nil
		})
		_, err = vm.Eval(chunk, luascript.CallOptions{
			Globals: map[string]luascript.Value{"capture": capture},
		})
		require.NoError(t, err)
		require.NotNil(t, retained)
		assert.NotPanics(t, func() {
			retained.Renew()
		})
	})

	t.Run("Renew does not clear active cancellation", func(t *testing.T) {
		chunk, err := luascript.Compile("cancel_renew.lua", []byte(`
			cancel_and_renew()
			return 42
		`), luascript.CompileOptions{})
		require.NoError(t, err)
		vm, err := luascript.NewVM(luascript.VMOptions{})
		require.NoError(t, err)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		cancelAndRenew := luascript.Func("cancel_and_renew", func(call *luascript.HostCall) ([]luascript.Value, error) {
			cancel()
			call.Renew()
			return nil, nil
		})
		_, err = vm.Eval(chunk, luascript.CallOptions{
			Context: ctx,
			Globals: map[string]luascript.Value{"cancel_and_renew": cancelAndRenew},
		})
		require.ErrorIs(t, err, luascript.ErrCanceled)
		require.ErrorIs(t, err, context.Canceled)
	})

	t.Run("Reset clears renewed totals on pooled VM", func(t *testing.T) {
		renewChunk, err := luascript.Compile("renew_once.lua", []byte(`
			charge_and_renew()
			return 1
		`), luascript.CompileOptions{})
		require.NoError(t, err)
		smallChunk, err := luascript.Compile("small.lua", []byte(`return 1 + 1`), luascript.CompileOptions{})
		require.NoError(t, err)

		vm, err := luascript.NewVM(luascript.VMOptions{})
		require.NoError(t, err)

		chargeAndRenew := luascript.Func("charge_and_renew", func(call *luascript.HostCall) ([]luascript.Value, error) {
			call.ChargeExecution(5_000)
			call.ChargeMemory(8_192)
			call.Renew()
			return nil, nil
		})
		res1, err := vm.Eval(renewChunk, luascript.CallOptions{
			Globals: map[string]luascript.Value{"charge_and_renew": chargeAndRenew},
		})
		require.NoError(t, err)
		assert.GreaterOrEqual(t, res1.Usage.ExecutionUnits, uint64(5_000))
		assert.GreaterOrEqual(t, res1.Usage.MemoryBytes, uint64(8_192))

		require.NoError(t, vm.Reset(luascript.Limits{}))

		res2, err := vm.Eval(smallChunk, luascript.CallOptions{})
		require.NoError(t, err)
		assert.Less(t, res2.Usage.ExecutionUnits, uint64(500))
		assert.Less(t, res2.Usage.MemoryBytes, uint64(4_096))
	})
}
