package vm

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/internal/compiler"
	rt "github.com/cafecito-games/luascript/internal/runtime"
)

func compileTestUnit(t *testing.T, name, source string) *compiler.Unit {
	t.Helper()
	unit, err := compiler.Compile(name, []byte(source), compiler.Options{})
	require.NoError(t, err)
	return unit
}

func TestMachineClosesToBeClosedVariablesOnUncaughtError(t *testing.T) {
	t.Run("eval closes in LIFO order with error message", func(t *testing.T) {
		unit := compileTestUnit(t, "close_eval.lua", `
			local first <close> = setmetatable({}, {
				__close = function(_, err)
					record("first:" .. tostring(err))
				end,
			})
			local second <close> = setmetatable({}, {
				__close = function(_, err)
					record("second:" .. tostring(err))
				end,
			})
			error("boom")
		`)

		machine := New(Limits{MaxExecutionUnits: 10_000, MaxMemoryBytes: 128 * 1024})
		var events []string
		recordFunction := machine.NewHostFunction("record", func(call *HostCall) ([]rt.Value, error) {
			arguments := call.Arguments()
			require.Len(t, arguments, 1)
			events = append(events, arguments[0].AsString())
			return nil, nil
		})

		usage, _, err := machine.Eval(context.Background(), unit, 0, false, 2, nil, func(env *rt.Table) error {
			machine.Runtime().SetTable(env, rt.StringValue("record"), rt.FunctionValue(recordFunction))
			return nil
		}, nil)

		require.Error(t, err)
		var runtimeErr *RuntimeError
		require.ErrorAs(t, err, &runtimeErr)
		assert.Contains(t, runtimeErr.Message, "boom")
		assert.Contains(t, runtimeErr.Traceback, "close_eval.lua")
		assert.Positive(t, usage.ExecutionUnits)
		require.Len(t, events, 2)
		assert.Contains(t, events[0], "second:")
		assert.Contains(t, events[0], "boom")
		assert.Contains(t, events[1], "first:")
		assert.Contains(t, events[1], "boom")
	})

	t.Run("call closes on error inside returned function", func(t *testing.T) {
		unit := compileTestUnit(t, "close_call.lua", `
			return function()
				local handle <close> = setmetatable({}, {
					__close = function(_, err)
						record(tostring(err))
					end,
				})
				error("call failed")
			end
		`)

		machine := New(Limits{MaxExecutionUnits: 10_000, MaxMemoryBytes: 128 * 1024})
		var closedWith string
		recordFunction := machine.NewHostFunction("record", func(call *HostCall) ([]rt.Value, error) {
			closedWith = call.Arguments()[0].AsString()
			return nil, nil
		})

		_, _, err := machine.Call(
			context.Background(),
			unit,
			0,
			false,
			2,
			nil,
			func(env *rt.Table) error {
				machine.Runtime().SetTable(env, rt.StringValue("record"), rt.FunctionValue(recordFunction))
				return nil
			},
			func([]rt.Value) ([]rt.Value, error) { return nil, nil },
			nil,
		)

		require.Error(t, err)
		assert.Contains(t, closedWith, "call failed")
	})

	t.Run("close metamethod error replaces original error", func(t *testing.T) {
		unit := compileTestUnit(t, "close_replace.lua", `
			local handle <close> = setmetatable({}, {
				__close = function()
					error("close error")
				end,
			})
			error("original error")
		`)

		machine := New(Limits{MaxExecutionUnits: 10_000, MaxMemoryBytes: 128 * 1024})
		_, _, err := machine.Eval(context.Background(), unit, 0, false, 1, nil, nil, nil)
		require.Error(t, err)
		var runtimeErr *RuntimeError
		require.ErrorAs(t, err, &runtimeErr)
		assert.Contains(t, runtimeErr.Message, "close error")
	})

	t.Run("close metamethod respects execution quota", func(t *testing.T) {
		unit := compileTestUnit(t, "close_quota.lua", `
			local handle <close> = setmetatable({}, {
				__close = function()
					while true do end
				end,
			})
			error("trigger close")
		`)

		machine := New(Limits{MaxExecutionUnits: 500, MaxMemoryBytes: 128 * 1024})
		usage, _, err := machine.Eval(context.Background(), unit, 0, false, 1, nil, nil, nil)
		require.ErrorIs(t, err, ErrExecutionLimitExceeded)
		assert.GreaterOrEqual(t, usage.ExecutionUnits, uint64(500))
	})
}

func TestMachineRecoveredHostPanicPreservesResourceUsage(t *testing.T) {
	unit := compileTestUnit(t, "host_panic.lua", `boom()`)
	machine := New(Limits{MaxExecutionUnits: 10_000, MaxMemoryBytes: 128 * 1024})
	boomFunction := machine.NewHostFunction("boom", func(call *HostCall) ([]rt.Value, error) {
		call.ChargeExecution(300)
		call.ChargeMemory(256)
		panic("host callback panic")
	})

	usage, _, err := machine.Eval(context.Background(), unit, 0, false, 2, nil, func(env *rt.Table) error {
		machine.Runtime().SetTable(env, rt.StringValue("boom"), rt.FunctionValue(boomFunction))
		return nil
	}, nil)

	require.Error(t, err)
	var panicErr *PanicError
	require.ErrorAs(t, err, &panicErr)
	assert.Equal(t, "host callback panic", panicErr.Value)
	assert.NotEmpty(t, panicErr.Stack)
	assert.GreaterOrEqual(t, usage.ExecutionUnits, uint64(300))
	assert.GreaterOrEqual(t, usage.MemoryBytes, uint64(256))
}

func TestMachineRecoveredHostPanicDuringCloseCleanupPreservesUsage(t *testing.T) {
	unit := compileTestUnit(t, "close_panic.lua", `
		local guard <close> = setmetatable({}, {
			__close = function()
				boom()
			end,
		})
		error("trigger close")
	`)
	machine := New(Limits{MaxExecutionUnits: 10_000, MaxMemoryBytes: 128 * 1024})
	boomFunction := machine.NewHostFunction("boom", func(call *HostCall) ([]rt.Value, error) {
		call.ChargeExecution(3_000)
		call.ChargeMemory(32_768)
		panic("close callback panic")
	})

	usage, _, err := machine.Eval(context.Background(), unit, 0, false, 2, nil, func(env *rt.Table) error {
		machine.Runtime().SetTable(env, rt.StringValue("boom"), rt.FunctionValue(boomFunction))
		return nil
	}, nil)

	require.Error(t, err)
	var panicErr *PanicError
	require.ErrorAs(t, err, &panicErr)
	assert.Equal(t, "close callback panic", panicErr.Value)
	assert.NotEmpty(t, panicErr.Stack)
	assert.GreaterOrEqual(t, usage.ExecutionUnits, uint64(3_000))
	assert.GreaterOrEqual(t, usage.MemoryBytes, uint64(32_768))
}

func TestMachineCompiledCodeCacheIsBounded(t *testing.T) {
	machine := New(Limits{MaxExecutionUnits: 10_000, MaxMemoryBytes: 128 * 1024})

	totalUnits := maxCompiledCodeCacheEntries + 44
	units := make([]*compiler.Unit, totalUnits)
	for index := range totalUnits {
		unit := compileTestUnit(t, fmt.Sprintf("unit_%d.lua", index), fmt.Sprintf("return %d", index))
		units[index] = unit

		var got int64
		_, _, err := machine.Eval(context.Background(), unit, 0, false, 1, nil, nil, func(results []rt.Value) error {
			require.Len(t, results, 1)
			got = results[0].AsInt()
			return nil
		})
		require.NoError(t, err)
		assert.Equal(t, int64(index), got)
		assert.LessOrEqual(t, len(machine.compiledCode), maxCompiledCodeCacheEntries)
	}

	assert.Len(t, machine.compiledCode, maxCompiledCodeCacheEntries)

	// A recently loaded unit stays cached across repeated executions.
	recentUnit := units[totalUnits-1]
	cachedCode := machine.compiledCode[recentUnit]
	require.NotNil(t, cachedCode)
	_, _, err := machine.Eval(context.Background(), recentUnit, 0, false, 1, nil, nil, nil)
	require.NoError(t, err)
	assert.Same(t, cachedCode, machine.compiledCode[recentUnit])

	// An evicted unit reloads cleanly without exceeding the cache bound.
	evictedUnit := units[0]
	_, stillPresent := machine.compiledCode[evictedUnit]
	assert.False(t, stillPresent)

	var reloaded int64
	_, _, err = machine.Eval(context.Background(), evictedUnit, 0, false, 1, nil, nil, func(results []rt.Value) error {
		require.Len(t, results, 1)
		reloaded = results[0].AsInt()
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, int64(0), reloaded)
	assert.Len(t, machine.compiledCode, maxCompiledCodeCacheEntries)
}

func TestMachineNilUnitReturnsErrorWithoutPanic(t *testing.T) {
	machine := New(Limits{MaxExecutionUnits: 10_000, MaxMemoryBytes: 128 * 1024})

	_, _, err := machine.Eval(context.Background(), nil, 0, false, 1, nil, nil, nil)
	require.ErrorIs(t, err, ErrNilUnit)

	_, _, err = machine.Call(context.Background(), nil, 0, false, 1, nil, nil, nil, nil)
	require.ErrorIs(t, err, ErrNilUnit)
}

func TestHostCallNilGuardsAndDetachedArguments(t *testing.T) {
	var nilCall *HostCall
	assert.Nil(t, nilCall.Arguments())
	assert.NotPanics(t, func() {
		nilCall.ChargeExecution(100)
		nilCall.ChargeMemory(100)
	})

	zeroCall := HostCall{}
	assert.Nil(t, zeroCall.Arguments())
	assert.NotPanics(t, func() {
		zeroCall.ChargeExecution(100)
		zeroCall.ChargeMemory(100)
	})

	unit := compileTestUnit(t, "detached_args.lua", `
		capture("first", 10)
		capture("second", 20)
	`)
	machine := New(Limits{MaxExecutionUnits: 10_000, MaxMemoryBytes: 128 * 1024})
	var captured [][]rt.Value
	captureFn := machine.NewHostFunction("capture", func(call *HostCall) ([]rt.Value, error) {
		args := call.Arguments()
		captured = append(captured, args)
		return nil, nil
	})

	_, _, err := machine.Eval(context.Background(), unit, 0, false, 2, nil, func(env *rt.Table) error {
		machine.Runtime().SetTable(env, rt.StringValue("capture"), rt.FunctionValue(captureFn))
		return nil
	}, nil)
	require.NoError(t, err)
	require.Len(t, captured, 2)
	require.Len(t, captured[0], 2)
	assert.Equal(t, "first", captured[0][0].AsString())
	assert.Equal(t, int64(10), captured[0][1].AsInt())
	require.Len(t, captured[1], 2)
	assert.Equal(t, "second", captured[1][0].AsString())
	assert.Equal(t, int64(20), captured[1][1].AsInt())
}

func TestErrorObserverDoesNotConsumeGuestQuota(t *testing.T) {
	unit := compileTestUnit(t, "boundary_err.lua", `failAtBoundary()`)
	machine := New(Limits{MaxExecutionUnits: 1_000, MaxMemoryBytes: 128 * 1024})
	failFn := machine.NewHostFunction("failAtBoundary", func(call *HostCall) ([]rt.Value, error) {
		unusedCPU := machine.Runtime().UnusedCPU()
		if unusedCPU > 1 {
			call.ChargeExecution(unusedCPU - 1)
		}
		unusedMem := machine.Runtime().UnusedMem()
		if unusedMem > 1 {
			call.ChargeMemory(unusedMem - 1)
		}
		// Pre-attach empty context so addNearestLuaContext does not format/meter
		// a new error string; this isolates errorObserverCont itself at 1 CPU / 1 byte remaining.
		return nil, rt.NewError(rt.StringValue("boundary error")).AddContext(nil, 0)
	})

	_, _, err := machine.Eval(context.Background(), unit, 0, false, 2, nil, func(env *rt.Table) error {
		machine.Runtime().SetTable(env, rt.StringValue("failAtBoundary"), rt.FunctionValue(failFn))
		return nil
	}, nil)
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrExecutionLimitExceeded)
	require.NotErrorIs(t, err, ErrMemoryLimitExceeded)
	var runtimeErr *RuntimeError
	require.ErrorAs(t, err, &runtimeErr)
	assert.Contains(t, runtimeErr.Message, "boundary error")
}
