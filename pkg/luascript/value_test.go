package luascript_test

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

func TestNonStrictDAGDecodingIsBounded(t *testing.T) {
	t.Run("returned 30-level DAG decodes in bounded memory via memoization", func(t *testing.T) {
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
		require.NoError(t, evalErr)
		assert.Less(t, result.Usage.MemoryBytes, uint64(32*1024))
		fields, ok := result.First().AsTable()
		require.True(t, ok)
		assert.Equal(t, fields["a"], fields["b"])
	})

	t.Run("30-level DAG passed to host function succeeds in bounded memory", func(t *testing.T) {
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
		result, evalErr := instance.Eval(chunk, luascript.CallOptions{
			Globals: map[string]luascript.Value{
				"sink": luascript.Func("sink", func(call *luascript.HostCall) ([]luascript.Value, error) {
					called = true
					fields, ok := call.Arg(0).AsTable()
					if ok {
						assert.Equal(t, fields["a"], fields["b"])
					}
					return nil, nil
				}),
			},
		})
		require.NoError(t, evalErr)
		assert.True(t, called)
		assert.Less(t, result.Usage.MemoryBytes, uint64(32*1024))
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
						_ = call.Arg(0)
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

	// Overriding _G alongside enough other globals to reach 1,024 total keys must not size for 2,048.
	countChunk, err := luascript.Compile("count_globals.lua", []byte(`
		local n = 0
		for _ in pairs(_G) do n = n + 1 end
		return n
	`), luascript.CompileOptions{})
	require.NoError(t, err)
	countResult, err := tightVM.Eval(countChunk, luascript.CallOptions{})
	require.NoError(t, err)
	baseTotal, ok := countResult.First().AsInt()
	require.True(t, ok)
	require.Greater(t, baseTotal, int64(1))
	extraFor1024 := int(1_024 - baseTotal)

	envChunk, err := luascript.Compile("return_g.lua", []byte(`return _G`), luascript.CompileOptions{})
	require.NoError(t, err)
	globalsWithG := make(map[string]luascript.Value, extraFor1024+1)
	globalsWithG["_G"] = luascript.Int(42)
	for index := range extraFor1024 {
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

	// Removing _G via Nil() alongside one more live global also leaves 1,024 total keys.
	globalsWithNilG := make(map[string]luascript.Value, extraFor1024+2)
	globalsWithNilG["_G"] = luascript.Nil()
	for index := range extraFor1024 + 1 {
		globalsWithNilG[fmt.Sprintf("g%04d", index)] = luascript.Int(int64(index))
	}
	nilGResult, err := envVM.Eval(chunk, luascript.CallOptions{Globals: globalsWithNilG})
	require.NoError(t, err)
	nilGVal, ok := nilGResult.First().AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(1), nilGVal)

	// Removing a stdlib global via Nil() alongside one more live global also leaves 1,024 total keys.
	globalsWithNilMath := make(map[string]luascript.Value, extraFor1024+2)
	globalsWithNilMath["math"] = luascript.Nil()
	for index := range extraFor1024 + 1 {
		globalsWithNilMath[fmt.Sprintf("g%04d", index)] = luascript.Int(int64(index))
	}
	nilMathResult, err := envVM.Eval(chunk, luascript.CallOptions{Globals: globalsWithNilMath})
	require.NoError(t, err)
	nilMathVal, ok := nilMathResult.First().AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(1), nilMathVal)

	// Small environments with injected globals must still enforce tight memory quotas on hash storage.
	tinyMemVM, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.Limits{
			MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
			MaxExecutionUnits: luascript.DefaultMaxExecutionUnits,
			MaxMemoryBytes:    768,
		},
	})
	require.NoError(t, err)
	smallGlobals := make(map[string]luascript.Value, 9)
	for index := range 9 {
		smallGlobals[string(rune('a'+index))] = luascript.Int(int64(index))
	}
	_, err = tinyMemVM.Eval(chunk, luascript.CallOptions{Globals: smallGlobals})
	require.ErrorIs(t, err, luascript.ErrMemoryLimitExceeded)

	// Initializing a call environment must also respect tight execution quotas.
	tinyCPUVM, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.Limits{
			MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
			MaxExecutionUnits: 1,
			MaxMemoryBytes:    luascript.DefaultMaxMemoryBytes,
		},
	})
	require.NoError(t, err)
	versionChunk, err := luascript.Compile("version.lua", []byte(`return _VERSION`), luascript.CompileOptions{})
	require.NoError(t, err)
	tinyCPUResult, err := tinyCPUVM.Eval(versionChunk, luascript.CallOptions{})
	require.ErrorIs(t, err, luascript.ErrExecutionLimitExceeded)
	assert.Equal(t, uint64(1), tinyCPUResult.Usage.ExecutionUnits)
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
	var panicErr *luascript.PanicError
	require.ErrorAs(t, evalErr, &panicErr)
	assert.Equal(t, "host close panic", panicErr.Value)
	assert.NotEmpty(t, panicErr.Stack)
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

func TestValueDecoderMetersSparseAndClearedTables(t *testing.T) {
	source := []byte(`
		local t = {}
		for i = 1, 512 do
			t["k" .. tostring(i)] = i
		end
		for i = 1, 511 do
			t["k" .. tostring(i)] = nil
		end
		for i = 1, 200 do
			sink(t)
		end
		return true
	`)
	chunk, err := luascript.Compile("cleared_tombstones.lua", source, luascript.CompileOptions{})
	require.NoError(t, err)

	for _, testCase := range []struct {
		name   string
		strict bool
	}{
		{name: "non-strict", strict: false},
		{name: "strict", strict: true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			limits := luascript.Limits{
				MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
				MaxExecutionUnits: 25_000,
				MaxMemoryBytes:    luascript.DefaultMaxMemoryBytes,
			}
			var instance *luascript.VM
			var createErr error
			if testCase.strict {
				instance, createErr = luascript.NewStrictVM(luascript.VMOptions{Limits: limits})
			} else {
				instance, createErr = luascript.NewVM(luascript.VMOptions{Limits: limits})
			}
			require.NoError(t, createErr)

			_, evalErr := instance.Eval(chunk, luascript.CallOptions{
				Globals: map[string]luascript.Value{
					"sink": luascript.Func("sink", func(call *luascript.HostCall) ([]luascript.Value, error) {
						_ = call.Arg(0)
						return nil, nil
					}),
				},
			})
			require.ErrorIs(t, evalErr, luascript.ErrExecutionLimitExceeded)
		})
	}
}

func TestHostFuncScalarArgDecodingAndAllocationIsMetered(t *testing.T) {
	t.Run("many scalar arguments charge CPU in a loop", func(t *testing.T) {
		source := []byte(`
			local args = {}
			for i = 1, 50 do
				args[i] = i
			end
			for i = 1, 500 do
				sink(table.unpack(args))
			end
			return true
		`)
		chunk, err := luascript.Compile("many_scalar_cpu.lua", source, luascript.CompileOptions{})
		require.NoError(t, err)

		instance, err := luascript.NewVM(luascript.VMOptions{
			Limits: luascript.Limits{
				MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
				MaxExecutionUnits: 15_000,
				MaxMemoryBytes:    luascript.DefaultMaxMemoryBytes,
			},
		})
		require.NoError(t, err)

		_, evalErr := instance.Eval(chunk, luascript.CallOptions{
			Globals: map[string]luascript.Value{
				"sink": luascript.Func("sink", func(call *luascript.HostCall) ([]luascript.Value, error) {
					return nil, nil
				}),
			},
		})
		require.ErrorIs(t, evalErr, luascript.ErrExecutionLimitExceeded)
	})

	t.Run("huge scalar argument list hits memory limit before allocating goArgs", func(t *testing.T) {
		controlSource := []byte(`
			local args = table.create(400)
			for i = 1, 400 do
				args[i] = i
			end
			markReached()
			local function noop(...) end
			noop(table.unpack(args))
		`)
		hostSource := []byte(`
			local args = table.create(400)
			for i = 1, 400 do
				args[i] = i
			end
			markReached()
			sink(table.unpack(args))
		`)
		controlChunk, err := luascript.Compile("many_scalar_control.lua", controlSource, luascript.CompileOptions{})
		require.NoError(t, err)
		hostChunk, err := luascript.Compile("many_scalar_mem.lua", hostSource, luascript.CompileOptions{})
		require.NoError(t, err)

		instance, err := luascript.NewVM(luascript.VMOptions{
			Limits: luascript.Limits{
				MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
				MaxExecutionUnits: 50_000,
				MaxMemoryBytes:    45_000,
			},
		})
		require.NoError(t, err)

		// Verify setup and table.unpack fit within the 45,000-byte limit when calling a Lua function.
		controlReached := false
		_, controlErr := instance.Eval(controlChunk, luascript.CallOptions{
			Globals: map[string]luascript.Value{
				"markReached": luascript.Func("markReached", func(call *luascript.HostCall) ([]luascript.Value, error) {
					controlReached = true
					return nil, nil
				}),
			},
		})
		require.NoError(t, controlErr)
		assert.True(t, controlReached)

		// Calling the host bridge with the same 400 scalar arguments exceeds memory quota before allocating goArgs.
		hostReached := false
		sinkCalled := false
		_, evalErr := instance.Eval(hostChunk, luascript.CallOptions{
			Globals: map[string]luascript.Value{
				"markReached": luascript.Func("markReached", func(call *luascript.HostCall) ([]luascript.Value, error) {
					hostReached = true
					return nil, nil
				}),
				"sink": luascript.Func("sink", func(call *luascript.HostCall) ([]luascript.Value, error) {
					sinkCalled = true
					return nil, nil
				}),
			},
		})
		require.ErrorIs(t, evalErr, luascript.ErrMemoryLimitExceeded)
		assert.True(t, hostReached)
		assert.False(t, sinkCalled)
	})
}

func TestGlobalsBuilderPrechecksCPUQuotaBeforeSorting(t *testing.T) {
	chunk, err := luascript.Compile("globals_cpu.lua", []byte(`return 1`), luascript.CompileOptions{})
	require.NoError(t, err)

	globals := make(map[string]luascript.Value, 5_000)
	for index := range 5_000 {
		globals[fmt.Sprintf("g%05d", index)] = luascript.Nil()
	}

	instance, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.Limits{
			MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
			MaxExecutionUnits: 500,
			MaxMemoryBytes:    luascript.DefaultMaxMemoryBytes,
		},
	})
	require.NoError(t, err)

	_, evalErr := instance.Eval(chunk, luascript.CallOptions{Globals: globals})
	require.ErrorIs(t, evalErr, luascript.ErrExecutionLimitExceeded)
}

func TestValueImmutabilityAndDefensiveCopying(t *testing.T) {
	// Mutating source map after Table() and FrozenTable() does not affect stored Values.
	srcMap := map[string]luascript.Value{"a": luascript.Int(1)}
	mutableVal := luascript.Table(srcMap)
	frozenVal := luascript.FrozenTable(srcMap)
	srcMap["a"] = luascript.Int(999)
	srcMap["extra"] = luascript.Int(2)

	for _, val := range []luascript.Value{mutableVal, frozenVal} {
		got, ok := val.AsTable()
		require.True(t, ok)
		require.Len(t, got, 1)
		n, isInt := got["a"].AsInt()
		require.True(t, isInt)
		assert.Equal(t, int64(1), n)

		// Mutating map returned by AsTable() does not affect subsequent calls.
		got["a"] = luascript.Int(777)
		got["injected"] = luascript.Bool(true)

		gotAgain, ok := val.AsTable()
		require.True(t, ok)
		require.Len(t, gotAgain, 1)
		nAgain, isInt := gotAgain["a"].AsInt()
		require.True(t, isInt)
		assert.Equal(t, int64(1), nAgain)
	}

	// Mutating source slice after List() and FrozenList() does not affect stored Values.
	srcSlice := []luascript.Value{luascript.Int(10), luascript.Int(20)}
	listVal := luascript.List(srcSlice)
	frozenListVal := luascript.FrozenList(srcSlice)
	srcSlice[0] = luascript.Int(999)

	for _, val := range []luascript.Value{listVal, frozenListVal} {
		got, ok := val.AsList()
		require.True(t, ok)
		require.Len(t, got, 2)
		n, isInt := got[0].AsInt()
		require.True(t, isInt)
		assert.Equal(t, int64(10), n)

		// Mutating slice returned by AsList() does not affect subsequent calls.
		got[0] = luascript.Int(555)
		gotAgain, ok := val.AsList()
		require.True(t, ok)
		nAgain, isInt := gotAgain[0].AsInt()
		require.True(t, isInt)
		assert.Equal(t, int64(10), nAgain)
	}

	// Concurrent AsTable() and VM.Call reads of a shared FrozenTable are race-free.
	chunk, err := luascript.Compile("read_frozen.lua", []byte(`return function(t) return t.x + t.y end`), luascript.CompileOptions{})
	require.NoError(t, err)
	shared := luascript.FrozenTable(map[string]luascript.Value{
		"x": luascript.Int(17),
		"y": luascript.Int(25),
	})
	var waitGroup sync.WaitGroup
	errCh := make(chan error, 8)
	for range 8 {
		waitGroup.Go(func() {
			vmInstance, vmErr := luascript.NewVM(luascript.VMOptions{})
			if vmErr != nil {
				errCh <- vmErr
				return
			}
			for range 20 {
				m, ok := shared.AsTable()
				if !ok {
					errCh <- errors.New("expected table")
					return
				}
				m["x"] = luascript.Int(0)
				res, callErr := vmInstance.Call(chunk, luascript.CallOptions{}, shared)
				if callErr != nil {
					errCh <- callErr
					return
				}
				sum, isInt := res.First().AsInt()
				if !isInt || sum != 42 {
					errCh <- fmt.Errorf("expected 42, got %v (isInt=%v)", sum, isInt)
					return
				}
			}
		})
	}
	waitGroup.Wait()
	close(errCh)
	for workerErr := range errCh {
		require.NoError(t, workerErr)
	}
}

func TestEmptyTableReturnsWritableMapInStrictAndNonStrictVMs(t *testing.T) {
	chunk, err := luascript.Compile("empty_tbl.lua", []byte(`return {}`), luascript.CompileOptions{})
	require.NoError(t, err)

	nonStrictVM, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)
	strictVM, err := luascript.NewStrictVM(luascript.VMOptions{})
	require.NoError(t, err)

	for _, instance := range []*luascript.VM{nonStrictVM, strictVM} {
		res, evalErr := instance.Eval(chunk, luascript.CallOptions{})
		require.NoError(t, evalErr)
		fields, ok := res.First().AsTable()
		require.True(t, ok)
		require.NotNil(t, fields)
		assert.Empty(t, fields)
		assert.NotPanics(t, func() {
			fields["k"] = luascript.Int(1)
		})
	}

	nilTable, ok := luascript.Table(nil).AsTable()
	require.True(t, ok)
	require.NotNil(t, nilTable)
	nilFrozen, ok := luascript.FrozenTable(nil).AsTable()
	require.True(t, ok)
	require.NotNil(t, nilFrozen)
	nilList, ok := luascript.List(nil).AsList()
	require.True(t, ok)
	require.NotNil(t, nilList)
}

func TestHostFuncReturnNestingTooDeepPreservesSentinel(t *testing.T) {
	deepVal := luascript.Int(1)
	for range 40 {
		deepVal = luascript.Table(map[string]luascript.Value{"child": deepVal})
	}

	for _, testCase := range []struct {
		name   string
		strict bool
	}{
		{name: "non-strict", strict: false},
		{name: "strict", strict: true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			var instance *luascript.VM
			var err error
			if testCase.strict {
				instance, err = luascript.NewStrictVM(luascript.VMOptions{})
			} else {
				instance, err = luascript.NewVM(luascript.VMOptions{})
			}
			require.NoError(t, err)

			deepSingle := luascript.Func("deepSingle", func(call *luascript.HostCall) ([]luascript.Value, error) {
				return []luascript.Value{deepVal}, nil
			})
			deepMulti := luascript.Func("deepMulti", func(call *luascript.HostCall) ([]luascript.Value, error) {
				return []luascript.Value{luascript.Int(1), deepVal}, nil
			})

			singleChunk, err := luascript.Compile("single.lua", []byte(`local v = deepSingle(); return v`), luascript.CompileOptions{})
			require.NoError(t, err)
			_, err = instance.Eval(singleChunk, luascript.CallOptions{
				Globals: map[string]luascript.Value{"deepSingle": deepSingle},
			})
			require.ErrorIs(t, err, luascript.ErrNestingTooDeep)
			var singleRuntimeErr *luascript.RuntimeError
			require.ErrorAs(t, err, &singleRuntimeErr)
			assert.Contains(t, singleRuntimeErr.Traceback, "deepSingle")
			assert.Contains(t, singleRuntimeErr.Traceback, "single.lua")

			multiChunk, err := luascript.Compile("multi.lua", []byte(`local a, b = deepMulti(); return a, b`), luascript.CompileOptions{})
			require.NoError(t, err)
			_, err = instance.Eval(multiChunk, luascript.CallOptions{
				Globals: map[string]luascript.Value{"deepMulti": deepMulti},
			})
			require.ErrorIs(t, err, luascript.ErrNestingTooDeep)
			var multiRuntimeErr *luascript.RuntimeError
			require.ErrorAs(t, err, &multiRuntimeErr)
			assert.Contains(t, multiRuntimeErr.Traceback, "deepMulti")
			assert.Contains(t, multiRuntimeErr.Traceback, "multi.lua")

			// Nested invocation via stdlib (string.gsub) preserves both ErrNestingTooDeep and the callback frame.
			gsubChunk, err := luascript.Compile("gsub.lua", []byte(`local value = string.gsub("x", "x", deepSingle); return value`), luascript.CompileOptions{})
			require.NoError(t, err)
			_, err = instance.Eval(gsubChunk, luascript.CallOptions{
				Globals: map[string]luascript.Value{"deepSingle": deepSingle},
			})
			require.ErrorIs(t, err, luascript.ErrNestingTooDeep)
			var gsubRuntimeErr *luascript.RuntimeError
			require.ErrorAs(t, err, &gsubRuntimeErr)
			assert.Contains(t, gsubRuntimeErr.Traceback, "deepSingle")
			assert.Contains(t, gsubRuntimeErr.Traceback, "gsub")
			assert.Contains(t, gsubRuntimeErr.Traceback, "gsub.lua")

			// Metamethod invocation preserves both the callback frame and the exact failing Lua line.
			metaChunk, err := luascript.Compile("meta.lua", []byte("local function f(t)\n\tt.tag = 7\n\treturn t + 1\nend\nlocal t = setmetatable({}, {__add = deepSingle})\nlocal result = f(t)\nreturn result\n"), luascript.CompileOptions{})
			require.NoError(t, err)
			_, err = instance.Eval(metaChunk, luascript.CallOptions{
				Globals: map[string]luascript.Value{"deepSingle": deepSingle},
			})
			require.ErrorIs(t, err, luascript.ErrNestingTooDeep)
			var metaRuntimeErr *luascript.RuntimeError
			require.ErrorAs(t, err, &metaRuntimeErr)
			assert.Contains(t, metaRuntimeErr.Traceback, "deepSingle")
			assert.Contains(t, metaRuntimeErr.Traceback, "meta.lua:3")

			// Deeply recursive (>32 frames) nested callback still preserves the failing callback and caller frames.
			deepGsubChunk, err := luascript.Compile("deep_gsub.lua", []byte(`
				local function descend(n)
					if n == 0 then
						return deepSingle() + 0
					end
					return descend(n - 1) + 0
				end
				return string.gsub("x", "x", function() return descend(40) end)
			`), luascript.CompileOptions{})
			require.NoError(t, err)
			_, err = instance.Eval(deepGsubChunk, luascript.CallOptions{
				Globals: map[string]luascript.Value{"deepSingle": deepSingle},
			})
			require.ErrorIs(t, err, luascript.ErrNestingTooDeep)
			var deepGsubRuntimeErr *luascript.RuntimeError
			require.ErrorAs(t, err, &deepGsubRuntimeErr)
			assert.Contains(t, deepGsubRuntimeErr.Traceback, "deepSingle")
			assert.Contains(t, deepGsubRuntimeErr.Traceback, "descend")
			assert.Contains(t, deepGsubRuntimeErr.Traceback, "gsub")

			// Multiple nested stdlib boundaries preserve intermediate Lua frames as well.
			nestedGsubChunk, err := luascript.Compile("nested.lua", []byte("local function middle()\n\tlocal s = string.gsub(\"i\", \"i\", deepSingle)\n\treturn s\nend\nlocal s = string.gsub(\"o\", \"o\", middle)\nreturn s\n"), luascript.CompileOptions{})
			require.NoError(t, err)
			_, err = instance.Eval(nestedGsubChunk, luascript.CallOptions{
				Globals: map[string]luascript.Value{"deepSingle": deepSingle},
			})
			require.ErrorIs(t, err, luascript.ErrNestingTooDeep)
			var nestedGsubRuntimeErr *luascript.RuntimeError
			require.ErrorAs(t, err, &nestedGsubRuntimeErr)
			assert.Contains(t, nestedGsubRuntimeErr.Traceback, "deepSingle")
			assert.Contains(t, nestedGsubRuntimeErr.Traceback, "middle")
			assert.Contains(t, nestedGsubRuntimeErr.Traceback, "nested.lua:2")
			assert.Contains(t, nestedGsubRuntimeErr.Traceback, "nested.lua:5")

			// A stdlib callback invoking a host metamethod preserves the exact failing Lua line.
			nestedMetaChunk, err := luascript.Compile("nested_meta.lua", []byte("local t = setmetatable({}, {__add = deepSingle})\nlocal function middle()\n\tt.tag = 7\n\treturn t + 1\nend\nlocal out = string.gsub(\"x\", \"x\", middle)\nreturn out\n"), luascript.CompileOptions{})
			require.NoError(t, err)
			_, err = instance.Eval(nestedMetaChunk, luascript.CallOptions{
				Globals: map[string]luascript.Value{"deepSingle": deepSingle},
			})
			require.ErrorIs(t, err, luascript.ErrNestingTooDeep)
			var nestedMetaRuntimeErr *luascript.RuntimeError
			require.ErrorAs(t, err, &nestedMetaRuntimeErr)
			assert.Contains(t, nestedMetaRuntimeErr.Traceback, "deepSingle")
			assert.Contains(t, nestedMetaRuntimeErr.Traceback, "middle")
			assert.Contains(t, nestedMetaRuntimeErr.Traceback, "nested_meta.lua:4")
			assert.Contains(t, nestedMetaRuntimeErr.Traceback, "gsub")
			assert.Contains(t, nestedMetaRuntimeErr.Traceback, "nested_meta.lua:6")

			// Caught via pcall succeeds with false.
			caughtChunk, err := luascript.Compile("caught.lua", []byte(`local ok = pcall(deepSingle); return ok`), luascript.CompileOptions{})
			require.NoError(t, err)
			res, err := instance.Eval(caughtChunk, luascript.CallOptions{
				Globals: map[string]luascript.Value{"deepSingle": deepSingle},
			})
			require.NoError(t, err)
			okVal, isBool := res.First().AsBool()
			require.True(t, isBool)
			assert.False(t, okVal)

			// A <close> handler that succeeds preserves ErrNestingTooDeep.
			closeOKChunk, err := luascript.Compile("close_ok.lua", []byte(`
				local g <close> = setmetatable({}, { __close = function() end })
				return deepSingle()
			`), luascript.CompileOptions{})
			require.NoError(t, err)
			_, err = instance.Eval(closeOKChunk, luascript.CallOptions{
				Globals: map[string]luascript.Value{"deepSingle": deepSingle},
			})
			require.ErrorIs(t, err, luascript.ErrNestingTooDeep)

			// A <close> handler that raises a new error replaces ErrNestingTooDeep.
			closeErrChunk, err := luascript.Compile("close_err.lua", []byte(`
				local g <close> = setmetatable({}, { __close = function() error("close override") end })
				return deepSingle()
			`), luascript.CompileOptions{})
			require.NoError(t, err)
			_, err = instance.Eval(closeErrChunk, luascript.CallOptions{
				Globals: map[string]luascript.Value{"deepSingle": deepSingle},
			})
			require.Error(t, err)
			require.NotErrorIs(t, err, luascript.ErrNestingTooDeep)
			var runtimeErr *luascript.RuntimeError
			require.ErrorAs(t, err, &runtimeErr)
			assert.Contains(t, runtimeErr.Message, "close override")
		})
	}
}

func TestNilAndZeroHostCallGuardsDoNotPanic(t *testing.T) {
	handleType, err := luascript.NewHandleType("GuardHandle", luascript.HandleTypeOptions{})
	require.NoError(t, err)

	var nilCall *luascript.HostCall
	assert.Nil(t, nilCall.Args())
	assert.True(t, nilCall.Arg(0).IsNil())
	assert.True(t, nilCall.NewHandle(handleType, "value").IsNil())
	_, err = nilCall.ArgInt(0)
	require.Error(t, err)
	_, err = nilCall.ArgString(0)
	require.Error(t, err)
	_, err = nilCall.ArgBool(0)
	require.Error(t, err)
	assert.NotPanics(t, func() {
		nilCall.ChargeExecution(10)
		nilCall.ChargeMemory(10)
	})

	zeroCall := luascript.HostCall{}
	assert.True(t, zeroCall.NewHandle(handleType, "value").IsNil())
	assert.NotPanics(t, func() {
		zeroCall.ChargeExecution(10)
		zeroCall.ChargeMemory(10)
	})
}

func TestStrictTableSequentialAndOutOfOrderIntegerKeys(t *testing.T) {
	strictVM, err := luascript.NewStrictVM(luascript.VMOptions{})
	require.NoError(t, err)

	// Dense sequential array fast path.
	denseChunk, err := luascript.Compile("dense.lua", []byte(`return {10, 20, 30, 40}`), luascript.CompileOptions{})
	require.NoError(t, err)
	res, err := strictVM.Eval(denseChunk, luascript.CallOptions{})
	require.NoError(t, err)
	items, ok := res.First().AsList()
	require.True(t, ok)
	require.Len(t, items, 4)
	for i, want := range []int64{10, 20, 30, 40} {
		got, isInt := items[i].AsInt()
		require.True(t, isInt)
		assert.Equal(t, want, got)
	}

	// Out-of-order integer keys that still form a dense 1..N sequence.
	outOfOrderChunk, err := luascript.Compile("out_of_order.lua", []byte(`
		local t = {}
		t[3] = 30
		t[1] = 10
		t[2] = 20
		t[4] = 40
		return t
	`), luascript.CompileOptions{})
	require.NoError(t, err)
	res, err = strictVM.Eval(outOfOrderChunk, luascript.CallOptions{})
	require.NoError(t, err)
	items, ok = res.First().AsList()
	require.True(t, ok)
	require.Len(t, items, 4)
	for i, want := range []int64{10, 20, 30, 40} {
		got, isInt := items[i].AsInt()
		require.True(t, isInt)
		assert.Equal(t, want, got)
	}

	// Sparse, mixed, and non-positive integer keys remain rejected.
	for _, script := range []string{
		`return {[1] = 10, [3] = 30}`,
		`return {[2] = 20}`,
		`return {10, a = 1}`,
		`return {a = 1, [1] = 10}`,
		`return {[0] = 1}`,
	} {
		chunk, compileErr := luascript.Compile("bad_strict.lua", []byte(script), luascript.CompileOptions{})
		require.NoError(t, compileErr)
		_, evalErr := strictVM.Eval(chunk, luascript.CallOptions{})
		require.ErrorIs(t, evalErr, luascript.ErrUnsupportedValue, "script: %s", script)
	}
}

func TestNonStrictPreservesUnsupportedValueTypeIdentity(t *testing.T) {
	t.Run("host callback distinguishes function from nil", func(t *testing.T) {
		source := []byte(`
			return function(ctx)
				local okFn, errFn = ctx.state.set("counter", function() end)
				local okNil, errNil = ctx.state.set("counter", nil)
				return okFn, errFn, okNil, errNil
			end
		`)
		chunk, err := luascript.Compile("state_set.lua", source, luascript.CompileOptions{})
		require.NoError(t, err)

		instance, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
		require.NoError(t, err)

		state := map[string]int64{"counter": 42}
		sawFunctionArg := false
		sawNilArg := false
		ctx := luascript.FrozenTable(map[string]luascript.Value{
			"state": luascript.FrozenTable(map[string]luascript.Value{
				"set": luascript.Func("state.set", func(call *luascript.HostCall) ([]luascript.Value, error) {
					key, keyErr := call.ArgString(0)
					if keyErr != nil {
						return nil, keyErr
					}
					val := call.Arg(1)
					if val.IsNil() {
						sawNilArg = true
						delete(state, key)
						return []luascript.Value{luascript.Bool(true), luascript.Nil()}, nil
					}
					if integer, ok := val.AsInt(); ok {
						state[key] = integer
						return []luascript.Value{luascript.Bool(true), luascript.Nil()}, nil
					}
					sawFunctionArg = true
					assert.Equal(t, luascript.KindUnsupported, val.Kind())
					assert.Equal(t, "unsupported", val.Kind().String())
					luaType, isUnsupported := val.UnsupportedType()
					assert.True(t, isUnsupported)
					assert.Equal(t, "function", luaType)
					assert.Equal(t, int64(42), state[key], "type mismatch must not clear existing state")
					return []luascript.Value{luascript.Bool(false), luascript.String("type mismatch: " + luaType)}, nil
				}),
			}),
		})

		result, err := instance.Call(chunk, luascript.CallOptions{}, ctx)
		require.NoError(t, err)
		require.Len(t, result.Values, 4)

		assert.True(t, sawFunctionArg)
		assert.True(t, sawNilArg)
		_, stillPresent := state["counter"]
		assert.False(t, stillPresent, "explicit nil should clear existing state")

		okFn, ok := result.Values[0].AsBool()
		require.True(t, ok)
		assert.False(t, okFn)
		errFn, ok := result.Values[1].AsString()
		require.True(t, ok)
		assert.Equal(t, "type mismatch: function", errFn)
		okNil, ok := result.Values[2].AsBool()
		require.True(t, ok)
		assert.True(t, okNil)
		assert.True(t, result.Values[3].IsNil())
	})

	t.Run("typed Arg helpers report concrete Lua type for unsupported values", func(t *testing.T) {
		chunk, err := luascript.Compile("typed_args.lua", []byte(`
			local ok1, err1 = pcall(need_int, function() end)
			local ok2, err2 = pcall(need_str, function() end)
			local ok3, err3 = pcall(need_bool, function() end)
			return ok1, err1, ok2, err2, ok3, err3
		`), luascript.CompileOptions{})
		require.NoError(t, err)

		instance, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
		require.NoError(t, err)

		result, err := instance.Eval(chunk, luascript.CallOptions{
			Globals: map[string]luascript.Value{
				"need_int": luascript.Func("need_int", func(call *luascript.HostCall) ([]luascript.Value, error) {
					_, argErr := call.ArgInt(0)
					return nil, argErr
				}),
				"need_str": luascript.Func("need_str", func(call *luascript.HostCall) ([]luascript.Value, error) {
					_, argErr := call.ArgString(0)
					return nil, argErr
				}),
				"need_bool": luascript.Func("need_bool", func(call *luascript.HostCall) ([]luascript.Value, error) {
					_, argErr := call.ArgBool(0)
					return nil, argErr
				}),
			},
		})
		require.NoError(t, err)
		require.Len(t, result.Values, 6)

		for _, pair := range []struct {
			okIndex  int
			errIndex int
			expected string
		}{
			{0, 1, "expected integer, got function"},
			{2, 3, "expected string, got function"},
			{4, 5, "expected boolean, got function"},
		} {
			okVal, ok := result.Values[pair.okIndex].AsBool()
			require.True(t, ok)
			assert.False(t, okVal)
			errMsg, ok := result.Values[pair.errIndex].AsString()
			require.True(t, ok)
			assert.Contains(t, errMsg, pair.expected)
		}
	})

	t.Run("Eval and nested tables preserve KindUnsupported and reject re-marshaling", func(t *testing.T) {
		chunk, err := luascript.Compile("ret_fn.lua", []byte(`return function() end, { fn = function() end }`), luascript.CompileOptions{})
		require.NoError(t, err)

		instance, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
		require.NoError(t, err)

		result, err := instance.Eval(chunk, luascript.CallOptions{})
		require.NoError(t, err)
		require.Len(t, result.Values, 2)

		fnVal := result.Values[0]
		assert.False(t, fnVal.IsNil())
		assert.Equal(t, luascript.KindUnsupported, fnVal.Kind())
		luaType, ok := fnVal.UnsupportedType()
		require.True(t, ok)
		assert.Equal(t, "function", luaType)

		fields, ok := result.Values[1].AsTable()
		require.True(t, ok)
		nestedFn := fields["fn"]
		assert.False(t, nestedFn.IsNil())
		assert.Equal(t, luascript.KindUnsupported, nestedFn.Kind())
		nestedType, ok := nestedFn.UnsupportedType()
		require.True(t, ok)
		assert.Equal(t, "function", nestedType)

		// Re-entering an unsupported Value into Lua is rejected instead of coercing to nil.
		echoChunk, err := luascript.Compile("echo.lua", []byte(`return function(v) return v end`), luascript.CompileOptions{})
		require.NoError(t, err)
		_, callErr := instance.Call(echoChunk, luascript.CallOptions{}, fnVal)
		require.ErrorIs(t, callErr, luascript.ErrUnsupportedValue)

		noopChunk, err := luascript.Compile("noop.lua", []byte(`return 1`), luascript.CompileOptions{})
		require.NoError(t, err)
		_, globalErr := instance.Eval(noopChunk, luascript.CallOptions{
			Globals: map[string]luascript.Value{"bad": fnVal},
		})
		require.ErrorIs(t, globalErr, luascript.ErrUnsupportedValue)

		// Returning an unsupported Value from a HostFunc preserves ErrUnsupportedValue.
		hostEchoChunk, err := luascript.Compile("host_echo.lua", []byte(`return echo(function() end)`), luascript.CompileOptions{})
		require.NoError(t, err)
		_, hostErr := instance.Eval(hostEchoChunk, luascript.CallOptions{
			Globals: map[string]luascript.Value{
				"echo": luascript.Func("echo", func(call *luascript.HostCall) ([]luascript.Value, error) {
					return []luascript.Value{call.Arg(0)}, nil
				}),
			},
		})
		require.ErrorIs(t, hostErr, luascript.ErrUnsupportedValue)
	})
}

func TestSharedTableDAGHostArgumentIsBounded(t *testing.T) {
	source := []byte(`
		return function(ctx)
			local t = {}
			for _ = 1, 12 do
				t = { a = t, b = t, c = t, d = t }
			end
			ctx.query(t)
		end
	`)
	chunk, err := luascript.Compile("dag_4x12.lua", source, luascript.CompileOptions{})
	require.NoError(t, err)

	t.Run("non-strict VM decodes shared DAG in bounded memory", func(t *testing.T) {
		instance, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
		require.NoError(t, err)

		called := false
		ctx := luascript.FrozenTable(map[string]luascript.Value{
			"query": luascript.Func("query", func(call *luascript.HostCall) ([]luascript.Value, error) {
				called = true
				fields, ok := call.Arg(0).AsTable()
				if ok {
					assert.Equal(t, fields["a"], fields["b"])
				}
				return nil, nil
			}),
		})

		result, callErr := instance.Call(chunk, luascript.CallOptions{}, ctx)
		require.NoError(t, callErr)
		assert.True(t, called)
		assert.Less(t, result.Usage.MemoryBytes, uint64(16*1024))
	})

	t.Run("strict VM rejects shared table reference immediately", func(t *testing.T) {
		instance, err := luascript.NewStrictVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
		require.NoError(t, err)

		called := false
		ctx := luascript.FrozenTable(map[string]luascript.Value{
			"query": luascript.Func("query", func(call *luascript.HostCall) ([]luascript.Value, error) {
				called = true
				return nil, nil
			}),
		})

		_, callErr := instance.Call(chunk, luascript.CallOptions{}, ctx)
		require.ErrorIs(t, callErr, luascript.ErrUnsupportedValue)
		assert.False(t, called)
	})
}

func TestFrozenTablePreservesFieldAssociations(t *testing.T) {
	keys := []string{"prefix12", "prefix1", "", "a\x00", "a", "\xff", "prefix123", "prefix", "z"}
	for n := 1; n <= len(keys); n++ {
		fields := make(map[string]luascript.Value, n)
		for i, key := range keys[:n] {
			fields[key] = luascript.Int(int64(i))
		}
		fields[keys[0]] = luascript.Nil()
		frozen := luascript.FrozenTable(fields)
		clear(fields)
		got, ok := frozen.AsTable()
		require.True(t, ok)
		require.Len(t, got, n)
		for i, key := range keys[:n] {
			want := luascript.Int(int64(i))
			if i == 0 {
				want = luascript.Nil()
			}
			require.Contains(t, got, key)
			assert.Equal(t, want, got[key])
		}
	}
}

func TestFullFrozenContextIdentityAcrossReset(t *testing.T) {
	chunk, err := luascript.Compile("full.lua", []byte(`
		return function(a, b, c)
			assert(a == b and a ~= c and a.shared == a.other and a.absent == nil)
			return a.shared.id, c.shared.id
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)
	vm, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
	require.NoError(t, err)
	fields := map[string]luascript.Value{
		"absent": luascript.Nil(),
		"a":      luascript.Int(1), "b": luascript.Int(2), "c": luascript.Int(3),
		"d": luascript.Int(4), "e": luascript.Int(5),
	}
	makeContext := func(id int64) luascript.Value {
		child := luascript.FrozenTable(map[string]luascript.Value{"id": luascript.Int(id)})
		fields["shared"], fields["other"] = child, child
		return luascript.FrozenTable(fields)
	}
	first := makeContext(1)
	for id := int64(2); id <= 4; id++ {
		second := makeContext(id)
		result, err := vm.Call(chunk, luascript.CallOptions{}, first, first, second)
		require.NoError(t, err)
		require.Equal(t, []luascript.Value{luascript.Int(1), luascript.Int(id)}, result.Values)
		require.NoError(t, vm.Reset(luascript.Limits{}))
	}
}
