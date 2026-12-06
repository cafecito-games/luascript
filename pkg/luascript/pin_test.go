package luascript_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

func TestPinUsageIdenticalAcrossCallsAndMatchesUnpinned(t *testing.T) {
	chunk, err := luascript.Compile("pin_usage.lua", []byte(`
		return function(config, items, callback)
			local total = config.base + config.nested.bonus
			for index = 1, #items do
				total = total + items[index]
			end
			return callback(total)
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	makeValues := func() (luascript.Value, luascript.Value, luascript.Value) {
		config := luascript.FrozenTable(map[string]luascript.Value{
			"base": luascript.Int(10),
			"nested": luascript.FrozenTable(map[string]luascript.Value{
				"bonus": luascript.Int(5),
				"label": luascript.String("pinned-config"),
			}),
		})
		items := luascript.FrozenList([]luascript.Value{
			luascript.Int(1),
			luascript.Int(2),
			luascript.Int(3),
			luascript.Int(4),
		})
		callback := luascript.Func("double", func(call *luascript.HostCall) ([]luascript.Value, error) {
			value, argErr := call.ArgInt(0)
			if argErr != nil {
				return nil, argErr
			}
			return []luascript.Value{luascript.Int(value * 2)}, nil
		})
		return config, items, callback
	}

	unpinnedVM, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)
	rawConfig, rawItems, rawCallback := makeValues()

	// Compare each pinnable value kind individually against an unpinned VM so
	// single-value conversion cache header accounting is identical.
	t.Run("FrozenTable", func(t *testing.T) {
		tableChunk, compileErr := luascript.Compile("table_only.lua", []byte(`
			return function(config)
				return config.base + config.nested.bonus, config.nested.label
			end
		`), luascript.CompileOptions{})
		require.NoError(t, compileErr)

		pinnedVM, vmErr := luascript.NewVM(luascript.VMOptions{})
		require.NoError(t, vmErr)
		pinnedConfig, pinErr := pinnedVM.Pin(rawConfig)
		require.NoError(t, pinErr)

		unpinnedResult, callErr := unpinnedVM.Call(tableChunk, luascript.CallOptions{}, rawConfig)
		require.NoError(t, callErr)
		pinnedCall1, callErr := pinnedVM.Call(tableChunk, luascript.CallOptions{}, pinnedConfig)
		require.NoError(t, callErr)
		pinnedCall2, callErr := pinnedVM.Call(tableChunk, luascript.CallOptions{}, pinnedConfig)
		require.NoError(t, callErr)

		assert.Equal(t, unpinnedResult.Values, pinnedCall1.Values)
		assert.Equal(t, unpinnedResult.Values, pinnedCall2.Values)
		assert.Equal(t, unpinnedResult.Usage, pinnedCall1.Usage)
		assert.Equal(t, pinnedCall1.Usage, pinnedCall2.Usage)
	})

	t.Run("FrozenList", func(t *testing.T) {
		listChunk, compileErr := luascript.Compile("list_only.lua", []byte(`
			return function(items)
				local sum = 0
				for index = 1, #items do
					sum = sum + items[index]
				end
				return sum
			end
		`), luascript.CompileOptions{})
		require.NoError(t, compileErr)

		pinnedVM, vmErr := luascript.NewVM(luascript.VMOptions{})
		require.NoError(t, vmErr)
		pinnedItems, pinErr := pinnedVM.Pin(rawItems)
		require.NoError(t, pinErr)

		unpinnedResult, callErr := unpinnedVM.Call(listChunk, luascript.CallOptions{}, rawItems)
		require.NoError(t, callErr)
		pinnedCall1, callErr := pinnedVM.Call(listChunk, luascript.CallOptions{}, pinnedItems)
		require.NoError(t, callErr)
		pinnedCall2, callErr := pinnedVM.Call(listChunk, luascript.CallOptions{}, pinnedItems)
		require.NoError(t, callErr)

		assert.Equal(t, unpinnedResult.Values, pinnedCall1.Values)
		assert.Equal(t, unpinnedResult.Values, pinnedCall2.Values)
		assert.Equal(t, unpinnedResult.Usage, pinnedCall1.Usage)
		assert.Equal(t, pinnedCall1.Usage, pinnedCall2.Usage)
	})

	t.Run("Func", func(t *testing.T) {
		funcChunk, compileErr := luascript.Compile("func_only.lua", []byte(`
			return function(callback)
				return callback(21)
			end
		`), luascript.CompileOptions{})
		require.NoError(t, compileErr)

		pinnedVM, vmErr := luascript.NewVM(luascript.VMOptions{})
		require.NoError(t, vmErr)
		pinnedCallback, pinErr := pinnedVM.Pin(rawCallback)
		require.NoError(t, pinErr)

		unpinnedResult, callErr := unpinnedVM.Call(funcChunk, luascript.CallOptions{}, rawCallback)
		require.NoError(t, callErr)
		pinnedCall1, callErr := pinnedVM.Call(funcChunk, luascript.CallOptions{}, pinnedCallback)
		require.NoError(t, callErr)
		pinnedCall2, callErr := pinnedVM.Call(funcChunk, luascript.CallOptions{}, pinnedCallback)
		require.NoError(t, callErr)

		assert.Equal(t, luascript.Int(42), pinnedCall1.First())
		assert.Equal(t, unpinnedResult.Values, pinnedCall1.Values)
		assert.Equal(t, unpinnedResult.Values, pinnedCall2.Values)
		assert.Equal(t, unpinnedResult.Usage, pinnedCall1.Usage)
		assert.Equal(t, pinnedCall1.Usage, pinnedCall2.Usage)
	})

	t.Run("CombinedConsecutiveCallsIdentical", func(t *testing.T) {
		pinnedVM, vmErr := luascript.NewVM(luascript.VMOptions{})
		require.NoError(t, vmErr)
		pinnedConfig, pinErr := pinnedVM.Pin(rawConfig)
		require.NoError(t, pinErr)
		pinnedItems, pinErr := pinnedVM.Pin(rawItems)
		require.NoError(t, pinErr)
		pinnedCallback, pinErr := pinnedVM.Pin(rawCallback)
		require.NoError(t, pinErr)

		call1, callErr := pinnedVM.Call(chunk, luascript.CallOptions{}, pinnedConfig, pinnedItems, pinnedCallback)
		require.NoError(t, callErr)
		call2, callErr := pinnedVM.Call(chunk, luascript.CallOptions{}, pinnedConfig, pinnedItems, pinnedCallback)
		require.NoError(t, callErr)

		assert.Equal(t, luascript.Int(50), call1.First())
		assert.Equal(t, call1.Values, call2.Values)
		assert.Equal(t, call1.Usage, call2.Usage)
	})
}

func TestPinChargedOncePerCallAcrossMultipleReferences(t *testing.T) {
	chunk, err := luascript.Compile("multi_ref.lua", []byte(`
		return function(first, second)
			return first == second, first.alpha + second.beta
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	shared := luascript.FrozenTable(map[string]luascript.Value{
		"alpha": luascript.Int(10),
		"beta":  luascript.Int(32),
	})

	unpinnedVM, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)
	pinnedVM, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	pinned, err := pinnedVM.Pin(shared)
	require.NoError(t, err)

	unpinnedResult, err := unpinnedVM.Call(chunk, luascript.CallOptions{}, shared, shared)
	require.NoError(t, err)
	pinnedResult, err := pinnedVM.Call(chunk, luascript.CallOptions{}, pinned, pinned)
	require.NoError(t, err)

	assert.Equal(t, []luascript.Value{luascript.Bool(true), luascript.Int(42)}, pinnedResult.Values)
	assert.Equal(t, unpinnedResult.Usage, pinnedResult.Usage)
}

func TestPinRejectsMutableValuesAndActiveVMs(t *testing.T) {
	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	_, err = instance.Pin(luascript.Table(map[string]luascript.Value{"k": luascript.Int(1)}))
	require.ErrorIs(t, err, luascript.ErrNotPinnable)

	_, err = instance.Pin(luascript.Table(nil))
	require.ErrorIs(t, err, luascript.ErrNotPinnable)

	_, err = instance.Pin(luascript.List([]luascript.Value{luascript.Int(1)}))
	require.ErrorIs(t, err, luascript.ErrNotPinnable)

	_, err = instance.Pin(luascript.List(nil))
	require.ErrorIs(t, err, luascript.ErrNotPinnable)

	handleType, err := luascript.NewHandleType("NestedHandle", luascript.HandleTypeOptions{})
	require.NoError(t, err)
	_, err = instance.Pin(luascript.FrozenTable(map[string]luascript.Value{
		"handle": handleType.New(1),
	}))
	require.ErrorIs(t, err, luascript.ErrNotPinnable)

	t.Run("RejectsRunningVM", func(t *testing.T) {
		var pinErr error
		chunk, compileErr := luascript.Compile("pin_running.lua", []byte(`
			return function(trigger)
				trigger()
			end
		`), luascript.CompileOptions{})
		require.NoError(t, compileErr)

		trigger := luascript.Func("trigger", func(_ *luascript.HostCall) ([]luascript.Value, error) {
			_, pinErr = instance.Pin(luascript.FrozenTable(map[string]luascript.Value{"a": luascript.Int(1)}))
			return nil, nil
		})
		_, callErr := instance.Call(chunk, luascript.CallOptions{}, trigger)
		require.NoError(t, callErr)
		require.Error(t, pinErr)
		var runtimeErr *luascript.RuntimeError
		require.ErrorAs(t, pinErr, &runtimeErr)
		assert.Contains(t, runtimeErr.Message, "reentrant")
	})

	t.Run("RejectsSuspendedVM", func(t *testing.T) {
		loopChunk, compileErr := luascript.Compile("pin_suspended.lua", []byte(`
			local sum = 0
			for i = 1, 5000 do
				sum = sum + i
			end
			return sum
		`), luascript.CompileOptions{})
		require.NoError(t, compileErr)

		require.NoError(t, instance.Reset(luascript.Limits{
			MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
			MaxExecutionUnits: 100,
			MaxMemoryBytes:    luascript.DefaultMaxMemoryBytes,
		}))
		_, suspended, startErr := instance.StartEval(loopChunk, luascript.CallOptions{})
		require.NoError(t, startErr)
		require.NotNil(t, suspended)
		defer suspended.Discard()

		_, pinErr := instance.Pin(luascript.FrozenTable(map[string]luascript.Value{"a": luascript.Int(1)}))
		require.ErrorIs(t, pinErr, luascript.ErrVMSuspended)
	})
}

func TestPinSurvivesResetAndRespectsNewLimits(t *testing.T) {
	chunk, err := luascript.Compile("pin_reset.lua", []byte(`
		return function(tbl)
			return tbl.key1 + tbl.key2 + tbl.key3 + tbl.key4
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.Limits{
			MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
			MaxExecutionUnits: 50_000,
			MaxMemoryBytes:    128 * 1024,
		},
	})
	require.NoError(t, err)

	pinned, err := instance.Pin(luascript.FrozenTable(map[string]luascript.Value{
		"key1": luascript.Int(10),
		"key2": luascript.Int(20),
		"key3": luascript.Int(30),
		"key4": luascript.Int(40),
	}))
	require.NoError(t, err)

	firstResult, err := instance.Call(chunk, luascript.CallOptions{}, pinned)
	require.NoError(t, err)
	assert.Equal(t, luascript.Int(100), firstResult.First())

	// Reset with different (larger) limits: pin must survive and report identical usage.
	require.NoError(t, instance.Reset(luascript.Limits{
		MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
		MaxExecutionUnits: 100_000,
		MaxMemoryBytes:    256 * 1024,
	}))
	secondResult, err := instance.Call(chunk, luascript.CallOptions{}, pinned)
	require.NoError(t, err)
	assert.Equal(t, luascript.Int(100), secondResult.First())
	assert.Equal(t, firstResult.Usage, secondResult.Usage)

	// Reset with limits too small to pay the synthetic fee: must fail with quota error.
	require.NoError(t, instance.Reset(luascript.Limits{
		MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
		MaxExecutionUnits: 50_000,
		MaxMemoryBytes:    firstResult.Usage.MemoryBytes - 1,
	}))
	_, err = instance.Call(chunk, luascript.CallOptions{}, pinned)
	require.ErrorIs(t, err, luascript.ErrMemoryLimitExceeded)

	// Reset back to adequate limits: pin still works identically.
	require.NoError(t, instance.Reset(luascript.DefaultLimits()))
	thirdResult, err := instance.Call(chunk, luascript.CallOptions{}, pinned)
	require.NoError(t, err)
	assert.Equal(t, luascript.Int(100), thirdResult.First())
	assert.Equal(t, firstResult.Usage, thirdResult.Usage)
}

func TestPinnedFuncSeesPerCallHostCall(t *testing.T) {
	type ctxKey struct{}

	chunk, err := luascript.Compile("pinned_func_hostcall.lua", []byte(`
		return function(fn, shouldRenew)
			return fn(shouldRenew)
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.Limits{
			MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
			MaxExecutionUnits: 10_000,
			MaxMemoryBytes:    128 * 1024,
		},
	})
	require.NoError(t, err)

	callbackErr := errors.New("callback failed")
	pinnedFunc, err := instance.Pin(luascript.Func("inspect", func(call *luascript.HostCall) ([]luascript.Value, error) {
		label, _ := call.Context().Value(ctxKey{}).(string)
		call.ChargeExecution(25)
		call.ChargeMemory(64)
		shouldRenew, argErr := call.ArgBool(0)
		if argErr != nil {
			return nil, argErr
		}
		if shouldRenew {
			call.Renew()
		}
		if label == "fail" {
			return nil, callbackErr
		}
		return []luascript.Value{luascript.String(label)}, nil
	}))
	require.NoError(t, err)

	ctx1 := context.WithValue(context.Background(), ctxKey{}, "call-one")
	res1, err := instance.Call(chunk, luascript.CallOptions{Context: ctx1}, pinnedFunc, luascript.Bool(false))
	require.NoError(t, err)
	assert.Equal(t, luascript.String("call-one"), res1.First())

	ctx2 := context.WithValue(context.Background(), ctxKey{}, "call-two")
	res2, err := instance.Call(chunk, luascript.CallOptions{Context: ctx2}, pinnedFunc, luascript.Bool(true))
	require.NoError(t, err)
	assert.Equal(t, luascript.String("call-two"), res2.First())
	assert.GreaterOrEqual(t, res2.Usage.ExecutionUnits, uint64(25))
	assert.GreaterOrEqual(t, res2.Usage.MemoryBytes, uint64(64))

	ctxFail := context.WithValue(context.Background(), ctxKey{}, "fail")
	failRes, err := instance.Call(chunk, luascript.CallOptions{Context: ctxFail}, pinnedFunc, luascript.Bool(false))
	require.ErrorIs(t, err, callbackErr)
	require.Len(t, failRes.CallbackErrors, 1)
	assert.ErrorIs(t, failRes.CallbackErrors[0], callbackErr)
}

func TestPinnedHandlePinsMetatableNotReceiver(t *testing.T) {
	type counter struct {
		name  string
		value int64
	}
	counterType, err := luascript.NewHandleType("Counter", luascript.HandleTypeOptions{
		Methods: map[string]luascript.HostFunc{
			"name": func(call *luascript.HostCall) ([]luascript.Value, error) {
				target := call.Receiver().(*counter)
				return []luascript.Value{luascript.String(target.name)}, nil
			},
		},
		Index: func(call *luascript.HostCall, field string) (luascript.Value, error) {
			target := call.Receiver().(*counter)
			if field == "value" {
				return luascript.Int(target.value), nil
			}
			return luascript.Nil(), nil
		},
	})
	require.NoError(t, err)

	chunk, err := luascript.Compile("pinned_handle.lua", []byte(`
		return function(target)
			return target:name(), target.value, tostring(target)
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	// Pinning the handle type pre-builds its metatable without pinning receivers.
	_, err = instance.Pin(counterType.New(nil))
	require.NoError(t, err)

	res1, err := instance.Call(chunk, luascript.CallOptions{}, counterType.New(&counter{name: "alpha", value: 1}))
	require.NoError(t, err)
	res2, err := instance.Call(chunk, luascript.CallOptions{}, counterType.New(&counter{name: "gamma", value: 2}))
	require.NoError(t, err)
	res3, err := instance.Call(chunk, luascript.CallOptions{}, counterType.New(&counter{name: "delta", value: 3}))
	require.NoError(t, err)

	assert.Equal(t, luascript.String("alpha"), res1.Values[0])
	assert.Equal(t, luascript.Int(1), res1.Values[1])
	assert.Equal(t, luascript.String("gamma"), res2.Values[0])
	assert.Equal(t, luascript.Int(2), res2.Values[1])
	assert.Equal(t, luascript.String("delta"), res3.Values[0])
	assert.Equal(t, luascript.Int(3), res3.Values[1])
	assert.Equal(t, res1.Values[2], res2.Values[2], "per-call handle tostring ID must remain identical across calls")
	assert.Equal(t, res2.Values[2], res3.Values[2], "per-call handle tostring ID must remain identical across calls")
	assert.Equal(t, res1.Usage.ExecutionUnits, res2.Usage.ExecutionUnits, "handle calls must charge identical execution units")
	assert.Equal(t, res2.Usage, res3.Usage, "consecutive handle calls must report identical usage")

	unpinnedVM, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)
	unpinned1, err := unpinnedVM.Call(chunk, luascript.CallOptions{}, counterType.New(&counter{name: "alpha", value: 1}))
	require.NoError(t, err)
	unpinned2, err := unpinnedVM.Call(chunk, luascript.CallOptions{}, counterType.New(&counter{name: "gamma", value: 2}))
	require.NoError(t, err)
	assert.Equal(t, unpinned1.Usage, res1.Usage, "pinned handle type first call must match unpinned usage")
	assert.Equal(t, unpinned2.Usage, res2.Usage, "pinned handle type subsequent call must match unpinned usage")
}

func TestPinnedValueDeterminismAcross100Calls(t *testing.T) {
	chunk, err := luascript.Compile("pin_determinism.lua", []byte(`
		return function(weights, labels, combine)
			local sum = 0
			for index = 1, #labels do
				local label = labels[index]
				sum = sum + weights[label] + math.random(1, 100)
			end
			return combine(sum)
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	pinnedWeights, err := instance.Pin(luascript.FrozenTable(map[string]luascript.Value{
		"a": luascript.Int(3),
		"b": luascript.Int(7),
		"c": luascript.Int(11),
	}))
	require.NoError(t, err)
	pinnedLabels, err := instance.Pin(luascript.FrozenList([]luascript.Value{
		luascript.String("a"),
		luascript.String("b"),
		luascript.String("c"),
	}))
	require.NoError(t, err)
	pinnedCombine, err := instance.Pin(luascript.Func("combine", func(call *luascript.HostCall) ([]luascript.Value, error) {
		val, argErr := call.ArgInt(0)
		if argErr != nil {
			return nil, argErr
		}
		return []luascript.Value{luascript.Int(val * 3)}, nil
	}))
	require.NoError(t, err)

	baseline, err := instance.Call(chunk, luascript.CallOptions{RandomSeed: 42}, pinnedWeights, pinnedLabels, pinnedCombine)
	require.NoError(t, err)

	for callIndex := range 100 {
		result, callErr := instance.Call(chunk, luascript.CallOptions{RandomSeed: 42}, pinnedWeights, pinnedLabels, pinnedCombine)
		require.NoError(t, callErr, "call %d failed", callIndex)
		assert.Equal(t, baseline.Values, result.Values, "call %d values diverged", callIndex)
		assert.Equal(t, baseline.Usage, result.Usage, "call %d usage diverged", callIndex)
	}
}

func TestPinnedValueCrossCallIsolationAndValueAPI(t *testing.T) {
	chunk, err := luascript.Compile("pin_isolation.lua", []byte(`
		return function(tbl)
			if leaked ~= nil then
				error("leaked reference across calls")
			end
			leaked = tbl
			local ok = pcall(function() tbl.x = 999 end)
			return ok, tbl.x
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	vm1, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)
	vm2, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	original := luascript.FrozenTable(map[string]luascript.Value{"x": luascript.Int(7)})
	pinned, err := vm1.Pin(original)
	require.NoError(t, err)

	// Re-pinning on the same VM is idempotent.
	repinned, err := vm1.Pin(pinned)
	require.NoError(t, err)
	assert.Equal(t, pinned, repinned)

	// Value inspection methods continue to work on PinnedValue.
	assert.Equal(t, luascript.KindTable, pinned.Kind())
	fields, ok := pinned.AsTable()
	require.True(t, ok)
	assert.Equal(t, luascript.Int(7), fields["x"])

	// Fresh _ENV prevents Lua from retaining references across calls, and the table stays frozen.
	res1, err := vm1.Call(chunk, luascript.CallOptions{}, pinned)
	require.NoError(t, err)
	assert.Equal(t, []luascript.Value{luascript.Bool(false), luascript.Int(7)}, res1.Values)

	res2, err := vm1.Call(chunk, luascript.CallOptions{}, pinned)
	require.NoError(t, err)
	assert.Equal(t, []luascript.Value{luascript.Bool(false), luascript.Int(7)}, res2.Values)

	// Passing a PinnedValue from vm1 into vm2 safely falls back to converting its original Value.
	resOtherVM, err := vm2.Call(chunk, luascript.CallOptions{}, pinned)
	require.NoError(t, err)
	assert.Equal(t, []luascript.Value{luascript.Bool(false), luascript.Int(7)}, resOtherVM.Values)
	assert.Equal(t, res1.Usage, resOtherVM.Usage)
}
