package luascript_test

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

func TestNonStrictDAGDecodingIsBounded(t *testing.T) {
	t.Run("returned 30-level DAG fails with quota error", func(t *testing.T) {
		source := []byte(`
			local t = { x = 1 }
			for i = 1, 30 do
				t = { a = t, b = t }
			end
			return t
		`)
		chunk, err := luascript.Compile("dag_return.lua", source, luascript.CompileOptions{})
		require.NoError(t, err)

		instance, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
		require.NoError(t, err)

		result, evalErr := instance.Eval(chunk, luascript.CallOptions{})
		require.Error(t, evalErr)
		assert.True(
			t,
			errors.Is(evalErr, luascript.ErrMemoryLimitExceeded) || errors.Is(evalErr, luascript.ErrExecutionLimitExceeded),
			"expected quota error, got %v",
			evalErr,
		)
		assert.Positive(t, result.Usage.MemoryBytes)
	})

	t.Run("30-level DAG passed to host function cannot be caught by pcall", func(t *testing.T) {
		source := []byte(`
			local t = { x = 1 }
			for i = 1, 30 do
				t = { a = t, b = t }
			end
			local ok = pcall(sink, t)
			return ok
		`)
		chunk, err := luascript.Compile("dag_host.lua", source, luascript.CompileOptions{})
		require.NoError(t, err)

		instance, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
		require.NoError(t, err)

		called := false
		_, evalErr := instance.Eval(chunk, luascript.CallOptions{
			Globals: map[string]luascript.Value{
				"sink": luascript.Func("sink", func(call *luascript.HostCall) ([]luascript.Value, error) {
					called = true
					return nil, nil
				}),
			},
		})
		require.Error(t, evalErr)
		assert.False(t, called)
		assert.True(
			t,
			errors.Is(evalErr, luascript.ErrMemoryLimitExceeded) || errors.Is(evalErr, luascript.ErrExecutionLimitExceeded),
			"expected quota error, got %v",
			evalErr,
		)
	})
}

func TestCyclicAndSharedTablesInStrictAndNonStrictVMs(t *testing.T) {
	cycleChunk, err := luascript.Compile("cycle.lua", []byte(`
		local a = {}
		a.self = a
		return a
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	sharedChunk, err := luascript.Compile("shared.lua", []byte(`
		local s = { x = 7 }
		return { a = s, b = s }
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	nonStrictVM, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	strictVM, err := luascript.NewStrictVM(luascript.VMOptions{})
	require.NoError(t, err)

	_, err = nonStrictVM.Eval(cycleChunk, luascript.CallOptions{})
	require.ErrorIs(t, err, luascript.ErrUnsupportedValue)

	_, err = strictVM.Eval(cycleChunk, luascript.CallOptions{})
	require.ErrorIs(t, err, luascript.ErrUnsupportedValue)

	sharedResult, err := nonStrictVM.Eval(sharedChunk, luascript.CallOptions{})
	require.NoError(t, err)
	fields, ok := sharedResult.First().AsTable()
	require.True(t, ok)
	aFields, ok := fields["a"].AsTable()
	require.True(t, ok)
	bFields, ok := fields["b"].AsTable()
	require.True(t, ok)
	aValue, ok := aFields["x"].AsInt()
	require.True(t, ok)
	bValue, ok := bFields["x"].AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(7), aValue)
	assert.Equal(t, int64(7), bValue)

	_, err = strictVM.Eval(sharedChunk, luascript.CallOptions{})
	require.ErrorIs(t, err, luascript.ErrUnsupportedValue)
}

func TestRepeatedHostFuncTableDecodingIsMetered(t *testing.T) {
	source := []byte(`
		local payload = {}
		for i = 1, 50 do
			payload["k" .. tostring(i)] = i
		end
		for i = 1, 500 do
			sink(payload)
		end
		return true
	`)
	chunk, err := luascript.Compile("amplify.lua", source, luascript.CompileOptions{})
	require.NoError(t, err)

	for _, testCase := range []struct {
		name   string
		strict bool
	}{
		{name: "non-strict", strict: false},
		{name: "strict", strict: true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			var instance *luascript.VM
			var createErr error
			if testCase.strict {
				instance, createErr = luascript.NewStrictVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
			} else {
				instance, createErr = luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
			}
			require.NoError(t, createErr)

			_, evalErr := instance.Eval(chunk, luascript.CallOptions{
				Globals: map[string]luascript.Value{
					"sink": luascript.Func("sink", func(call *luascript.HostCall) ([]luascript.Value, error) {
						return nil, nil
					}),
				},
			})
			require.Error(t, evalErr)
			assert.True(
				t,
				errors.Is(evalErr, luascript.ErrMemoryLimitExceeded) || errors.Is(evalErr, luascript.ErrExecutionLimitExceeded),
				"expected quota error, got %v",
				evalErr,
			)
		})
	}
}

func TestNonStrictTableKeysDoNotCollideOnEmptyString(t *testing.T) {
	source := []byte(`
		local keyTable = {}
		local keyFunction = function() end
		return {
			[true] = 1,
			[false] = 2,
			[keyTable] = 3,
			[keyFunction] = 4,
			[""] = 5,
		}
	`)
	chunk, err := luascript.Compile("keys.lua", source, luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	result, err := instance.Eval(chunk, luascript.CallOptions{})
	require.NoError(t, err)

	fields, ok := result.First().AsTable()
	require.True(t, ok)
	assert.Len(t, fields, 5)

	trueVal, ok := fields["true"].AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(1), trueVal)

	falseVal, ok := fields["false"].AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(2), falseVal)

	emptyVal, ok := fields[""].AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(5), emptyVal)
}

func TestNonStrictTableKeyWithCyclicMetatableNameDoesNotOverflow(t *testing.T) {
	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	cyclicChunk, err := luascript.Compile("cyclic_meta_key.lua", []byte(`
		local key = {}
		setmetatable(key, { __name = key })
		local tbl = {}
		tbl[key] = tbl
		return tbl
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	_, err = instance.Eval(cyclicChunk, luascript.CallOptions{})
	require.ErrorIs(t, err, luascript.ErrUnsupportedValue)

	plainChunk, err := luascript.Compile("plain_meta_key.lua", []byte(`
		local key = {}
		setmetatable(key, { __name = key })
		return { [key] = 42 }
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	_, err = instance.Eval(plainChunk, luascript.CallOptions{})
	require.ErrorIs(t, err, luascript.ErrUnsupportedValue)

	funcMetaChunk, err := luascript.Compile("func_meta_key.lua", []byte(`
		local key = setmetatable({}, { __name = function() end })
		return { [key] = 1, ["table#1"] = 2 }
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	result, err := instance.Eval(funcMetaChunk, luascript.CallOptions{})
	require.NoError(t, err)
	fields, ok := result.First().AsTable()
	require.True(t, ok)
	assert.Len(t, fields, 2)
	literalVal, ok := fields["table#1"].AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(2), literalVal)
}

func TestToBeClosedRunsOnUncaughtErrorThroughPublicAPI(t *testing.T) {
	source := []byte(`
		return function(notify)
			local guard <close> = setmetatable({}, {
				__close = function(_, err)
					notify(tostring(err))
				end,
			})
			error("unhandled failure")
		end
	`)
	chunk, err := luascript.Compile("public_close.lua", source, luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	var observed string
	notify := luascript.Func("notify", func(call *luascript.HostCall) ([]luascript.Value, error) {
		message, argErr := call.ArgString(0)
		if argErr != nil {
			return nil, argErr
		}
		observed = message
		return nil, nil
	})

	_, err = instance.Call(chunk, luascript.CallOptions{}, notify)
	require.Error(t, err)
	var runtimeErr *luascript.RuntimeError
	require.ErrorAs(t, err, &runtimeErr)
	assert.Contains(t, runtimeErr.Message, "unhandled failure")
	assert.Contains(t, observed, "unhandled failure")
}

func TestStrictHostArgumentErrorInsidePcallStillFailsRun(t *testing.T) {
	source := []byte(`
		return function(callback)
			local ok = pcall(callback, function() end)
			return ok
		end
	`)
	chunk, err := luascript.Compile("strict_pcall.lua", source, luascript.CompileOptions{})
	require.NoError(t, err)

	strictVM, err := luascript.NewStrictVM(luascript.VMOptions{})
	require.NoError(t, err)

	callback := luascript.Func("callback", func(call *luascript.HostCall) ([]luascript.Value, error) {
		return nil, nil
	})

	_, err = strictVM.Call(chunk, luascript.CallOptions{}, callback)
	var argErr *luascript.HostArgumentError
	require.ErrorAs(t, err, &argErr)
	assert.Equal(t, "callback", argErr.Function)
	assert.Equal(t, 1, argErr.Index)
	require.ErrorIs(t, err, luascript.ErrUnsupportedValue)
}

func TestValueAccessorsAndRoundTrip(t *testing.T) {
	assert.True(t, luascript.Nil().IsNil())

	bTrue, ok := luascript.Bool(true).AsBool()
	assert.True(t, ok)
	assert.True(t, bTrue)

	bFalse, ok := luascript.Bool(false).AsBool()
	assert.True(t, ok)
	assert.False(t, bFalse)

	minInt, ok := luascript.Int(math.MinInt64).AsInt()
	assert.True(t, ok)
	assert.Equal(t, int64(math.MinInt64), minInt)

	widened, ok := luascript.Int(-42).AsFloat()
	assert.True(t, ok)
	assert.InDelta(t, -42.0, widened, 0)

	floatVal, ok := luascript.Float(-3.5).AsFloat()
	assert.True(t, ok)
	assert.InDelta(t, -3.5, floatVal, 0)

	strVal, ok := luascript.String("hello").AsString()
	assert.True(t, ok)
	assert.Equal(t, "hello", strVal)

	frozen := luascript.FrozenTable(map[string]luascript.Value{
		"b": luascript.Int(2),
		"a": luascript.Int(1),
	})
	fields, ok := frozen.AsTable()
	require.True(t, ok)
	assert.Len(t, fields, 2)

	listVal := luascript.FrozenList([]luascript.Value{luascript.Int(10), luascript.Int(20)})
	items, ok := listVal.AsList()
	require.True(t, ok)
	assert.Len(t, items, 2)
}

func TestHostListCapacityRespectsMemoryQuotaAndNilEntries(t *testing.T) {
	chunk, err := luascript.Compile("list_len.lua", []byte(`return function(items) return #items end`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.Limits{
			MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
			MaxExecutionUnits: 100_000,
			MaxMemoryBytes:    64 * 1024,
		},
	})
	require.NoError(t, err)

	nilItems := make([]luascript.Value, 20_000)
	result, err := instance.Call(chunk, luascript.CallOptions{}, luascript.List(nilItems))
	require.NoError(t, err)
	length, ok := result.First().AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(0), length)

	nonNilItems := make([]luascript.Value, 20_000)
	for index := range nonNilItems {
		nonNilItems[index] = luascript.Int(int64(index + 1))
	}
	_, err = instance.Call(chunk, luascript.CallOptions{}, luascript.List(nonNilItems))
	require.ErrorIs(t, err, luascript.ErrMemoryLimitExceeded)

	sparseChunk, err := luascript.Compile("list_sparse.lua", []byte(`return function(items) return items[20000] end`), luascript.CompileOptions{})
	require.NoError(t, err)

	sparseItems := make([]luascript.Value, 20_000)
	sparseItems[19_999] = luascript.Int(99)
	sparseResult, err := instance.Call(sparseChunk, luascript.CallOptions{}, luascript.List(sparseItems))
	require.NoError(t, err)
	sparseVal, ok := sparseResult.First().AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(99), sparseVal)

	// Dense prefix with a distant entry must still fit within 128 KiB.
	prefixVM, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.Limits{
			MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
			MaxExecutionUnits: 100_000,
			MaxMemoryBytes:    128 * 1024,
		},
	})
	require.NoError(t, err)
	prefixAndDistant := make([]luascript.Value, 20_000)
	for index := range 2_048 {
		prefixAndDistant[index] = luascript.Int(int64(index + 1))
	}
	prefixAndDistant[19_999] = luascript.Int(777)
	prefixResult, err := prefixVM.Call(sparseChunk, luascript.CallOptions{}, luascript.List(prefixAndDistant))
	require.NoError(t, err)
	distantVal, ok := prefixResult.First().AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(777), distantVal)

	// A gap near a power-of-two boundary must not trigger oversized non-power-of-two array growth.
	gapChunk, err := luascript.Compile("list_gap.lua", []byte(`return function(t) return t[1003] end`), luascript.CompileOptions{})
	require.NoError(t, err)
	gapItems := make([]luascript.Value, 1_003)
	for index := range 1_000 {
		gapItems[index] = luascript.Int(int64(index + 1))
	}
	gapItems[1_001] = luascript.Int(1002)
	gapItems[1_002] = luascript.Int(1003)
	gapResult, err := instance.Call(gapChunk, luascript.CallOptions{}, luascript.List(gapItems))
	require.NoError(t, err)
	gapVal, ok := gapResult.First().AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(1003), gapVal)

	// Appending to a mutable list of 1,000 items must fit within 64 KiB without doubling to 2,000.
	appendChunk, err := luascript.Compile("list_append.lua", []byte(`return function(t) t[1001] = 7 return t[1001] end`), luascript.CompileOptions{})
	require.NoError(t, err)
	thousandItems := make([]luascript.Value, 1_000)
	for index := range thousandItems {
		thousandItems[index] = luascript.Int(int64(index + 1))
	}
	appendResult, err := instance.Call(appendChunk, luascript.CallOptions{}, luascript.List(thousandItems))
	require.NoError(t, err)
	appendedVal, ok := appendResult.First().AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(7), appendedVal)

	// A huge host list returned from a callback must not pre-scan past the CPU limit.
	tightCPU, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.Limits{
			MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
			MaxExecutionUnits: 500,
			MaxMemoryBytes:    luascript.DefaultMaxMemoryBytes,
		},
	})
	require.NoError(t, err)
	loadChunk, err := luascript.Compile("load_items.lua", []byte(`return loadItems()`), luascript.CompileOptions{})
	require.NoError(t, err)
	hugeList := luascript.List(make([]luascript.Value, 1_000_000))
	loadResult, loadErr := tightCPU.Eval(loadChunk, luascript.CallOptions{
		Globals: map[string]luascript.Value{
			"loadItems": luascript.Func("loadItems", func(call *luascript.HostCall) ([]luascript.Value, error) {
				return []luascript.Value{hugeList}, nil
			}),
		},
	})
	require.ErrorIs(t, loadErr, luascript.ErrExecutionLimitExceeded)
	assert.GreaterOrEqual(t, loadResult.Usage.ExecutionUnits, uint64(500))

	// A huge mutable Table returned from a callback must fail quota before scanning fields.
	hugeFields := make(map[string]luascript.Value, 100_000)
	for index := range 100_000 {
		hugeFields[fmt.Sprintf("k%d", index)] = luascript.Int(int64(index))
	}
	hugeTable := luascript.Table(hugeFields)
	tableChunk, err := luascript.Compile("load_table.lua", []byte(`return loadTable()`), luascript.CompileOptions{})
	require.NoError(t, err)
	_, tableErr := tightCPU.Eval(tableChunk, luascript.CallOptions{
		Globals: map[string]luascript.Value{
			"loadTable": luascript.Func("loadTable", func(call *luascript.HostCall) ([]luascript.Value, error) {
				return []luascript.Value{hugeTable}, nil
			}),
		},
	})
	require.ErrorIs(t, tableErr, luascript.ErrExecutionLimitExceeded)
}

func TestNilValuedFrozenTableFieldsDoNotConsumeKeyQuota(t *testing.T) {
	chunk, err := luascript.Compile("nil_field.lua", []byte(`return function(t) return next(t) == nil end`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.Limits{
			MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
			MaxExecutionUnits: 10_000,
			MaxMemoryBytes:    8 * 1024,
		},
	})
	require.NoError(t, err)

	frozen := luascript.FrozenTable(map[string]luascript.Value{
		strings.Repeat("x", 8192): luascript.Nil(),
	})
	result, err := instance.Call(chunk, luascript.CallOptions{}, frozen)
	require.NoError(t, err)
	isEmpty, ok := result.First().AsBool()
	require.True(t, ok)
	assert.True(t, isEmpty)
}

func TestGlobalsCapacityPrecheckHandlesNilAndNonNilEntries(t *testing.T) {
	chunk, err := luascript.Compile("globals.lua", []byte(`return 1`), luascript.CompileOptions{})
	require.NoError(t, err)

	nilGlobals := make(map[string]luascript.Value, 2_047)
	nilFuncGlobals := make(map[string]luascript.Value, 2_047)
	nonNilGlobals := make(map[string]luascript.Value, 2_047)
	for index := range 2_047 {
		name := fmt.Sprintf("g%04d", index)
		nilGlobals[name] = luascript.Nil()
		nilFuncGlobals[name] = luascript.Func(name, nil)
		nonNilGlobals[name] = luascript.Int(int64(index))
	}

	tightVM, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.Limits{
			MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
			MaxExecutionUnits: 10_000,
			MaxMemoryBytes:    64 * 1024,
		},
	})
	require.NoError(t, err)

	result, err := tightVM.Eval(chunk, luascript.CallOptions{Globals: nilGlobals})
	require.NoError(t, err)
	val, ok := result.First().AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(1), val)

	nilFuncResult, err := tightVM.Eval(chunk, luascript.CallOptions{Globals: nilFuncGlobals})
	require.NoError(t, err)
	nilFuncVal, ok := nilFuncResult.First().AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(1), nilFuncVal)

	boundedVM, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.Limits{
			MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
			MaxExecutionUnits: 10_000,
			MaxMemoryBytes:    100_000,
		},
	})
	require.NoError(t, err)

	_, err = boundedVM.Eval(chunk, luascript.CallOptions{Globals: nonNilGlobals})
	require.ErrorIs(t, err, luascript.ErrMemoryLimitExceeded)

	// Overriding _G alongside 1,023 other globals leaves 1,024 total keys and must not size for 2,048.
	envChunk, err := luascript.Compile("return_g.lua", []byte(`return _G`), luascript.CompileOptions{})
	require.NoError(t, err)
	globalsWithG := make(map[string]luascript.Value, 1_024)
	globalsWithG["_G"] = luascript.Int(42)
	for index := range 1_023 {
		globalsWithG[fmt.Sprintf("g%04d", index)] = luascript.Int(int64(index))
	}
	envVM, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.Limits{
			MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
			MaxExecutionUnits: luascript.DefaultMaxExecutionUnits,
			MaxMemoryBytes:    117_000,
		},
	})
	require.NoError(t, err)
	envResult, err := envVM.Eval(envChunk, luascript.CallOptions{Globals: globalsWithG})
	require.NoError(t, err)
	envVal, ok := envResult.First().AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(42), envVal)

	// Removing _G via Nil() alongside 1,024 live globals also leaves 1,024 total keys.
	globalsWithNilG := make(map[string]luascript.Value, 1_025)
	globalsWithNilG["_G"] = luascript.Nil()
	for index := range 1_024 {
		globalsWithNilG[fmt.Sprintf("g%04d", index)] = luascript.Int(int64(index))
	}
	nilGResult, err := envVM.Eval(chunk, luascript.CallOptions{Globals: globalsWithNilG})
	require.NoError(t, err)
	nilGVal, ok := nilGResult.First().AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(1), nilGVal)
}

func TestPublicAPIHostPanicDuringCloseCleanupPreservesUsage(t *testing.T) {
	chunk, err := luascript.Compile("public_close_panic.lua", []byte(`
		local guard <close> = setmetatable({}, {
			__close = function()
				boom()
			end,
		})
		error("trigger")
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	result, evalErr := instance.Eval(chunk, luascript.CallOptions{
		Globals: map[string]luascript.Value{
			"boom": luascript.Func("boom", func(call *luascript.HostCall) ([]luascript.Value, error) {
				call.ChargeExecution(3_000)
				call.ChargeMemory(32_768)
				panic("host close panic")
			}),
		},
	})
	require.Error(t, evalErr)
	var runtimeErr *luascript.RuntimeError
	require.ErrorAs(t, evalErr, &runtimeErr)
	assert.Contains(t, runtimeErr.Message, "host close panic")
	assert.GreaterOrEqual(t, result.Usage.ExecutionUnits, uint64(3_000))
	assert.GreaterOrEqual(t, result.Usage.MemoryBytes, uint64(32_768))
}

func TestReentrantEvalAndResetRejectedWithoutDisablingOuterQuotas(t *testing.T) {
	outerChunk, err := luascript.Compile("outer.lua", []byte(`hook(); return true`), luascript.CompileOptions{})
	require.NoError(t, err)
	innerChunk, err := luascript.Compile("inner.lua", []byte(`return 1`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
	require.NoError(t, err)

	var nestedEvalErr, nestedResetErr error
	result, evalErr := instance.Eval(outerChunk, luascript.CallOptions{
		Globals: map[string]luascript.Value{
			"hook": luascript.Func("hook", func(call *luascript.HostCall) ([]luascript.Value, error) {
				_, nestedEvalErr = instance.Eval(innerChunk, luascript.CallOptions{})
				nestedResetErr = instance.Reset(luascript.DefaultLimits())
				call.ChargeExecution(luascript.DefaultMaxExecutionUnits)
				return nil, nil
			}),
		},
	})
	require.Error(t, nestedEvalErr)
	require.Error(t, nestedResetErr)
	require.ErrorIs(t, evalErr, luascript.ErrExecutionLimitExceeded)
	assert.GreaterOrEqual(t, result.Usage.ExecutionUnits, luascript.DefaultMaxExecutionUnits)
}
