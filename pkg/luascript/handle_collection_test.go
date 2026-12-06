package luascript_test

import (
	"cmp"
	"errors"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

type testInventory struct {
	owner string
	items []string
}

type testSortedMap struct {
	entries map[string]int64
}

func (store *testSortedMap) sortedKeys() []string {
	keys := make([]string, 0, len(store.entries))
	for key := range store.entries {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, cmp.Compare)
	return keys
}

func newTestInventoryType(t *testing.T) *luascript.HandleType {
	t.Helper()
	inventoryType, err := luascript.NewHandleType("Inventory", luascript.HandleTypeOptions{
		Methods: map[string]luascript.HostFunc{
			"owner": func(call *luascript.HostCall) ([]luascript.Value, error) {
				inventory := call.Receiver().(*testInventory)
				return []luascript.Value{luascript.String(inventory.owner)}, nil
			},
		},
		Index: func(call *luascript.HostCall, field string) (luascript.Value, error) {
			inventory := call.Receiver().(*testInventory)
			switch field {
			case "owner":
				return luascript.String("shadowed-owner"), nil
			case "count":
				return luascript.Int(int64(len(inventory.items))), nil
			default:
				return luascript.Nil(), nil
			}
		},
		IndexInt: func(call *luascript.HostCall, index int64) (luascript.Value, error) {
			inventory := call.Receiver().(*testInventory)
			if index < 1 || index > int64(len(inventory.items)) {
				return luascript.Nil(), nil
			}
			item := inventory.items[index-1]
			if item == "" {
				return luascript.Nil(), nil
			}
			return luascript.String(item), nil
		},
		Len: func(call *luascript.HostCall) (int64, error) {
			inventory := call.Receiver().(*testInventory)
			return int64(len(inventory.items)), nil
		},
		Iterate: func(call *luascript.HostCall, previousKey luascript.Value) (luascript.Value, luascript.Value, error) {
			inventory := call.Receiver().(*testInventory)
			var nextIndex int64 = 1
			if !previousKey.IsNil() {
				prev, ok := previousKey.AsInt()
				if !ok {
					return luascript.Nil(), luascript.Nil(), errors.New("invalid inventory key")
				}
				nextIndex = prev + 1
			}
			if nextIndex < 1 || nextIndex > int64(len(inventory.items)) {
				return luascript.Nil(), luascript.Nil(), nil
			}
			return luascript.Int(nextIndex), luascript.String(inventory.items[nextIndex-1]), nil
		},
	})
	require.NoError(t, err)
	return inventoryType
}

func TestHandleLenOperator(t *testing.T) {
	inventoryType := newTestInventoryType(t)
	plainType, err := luascript.NewHandleType("Plain", luascript.HandleTypeOptions{})
	require.NoError(t, err)

	negativeLenType, err := luascript.NewHandleType("BadLen", luascript.HandleTypeOptions{
		Len: func(_ *luascript.HostCall) (int64, error) {
			return -3, nil
		},
	})
	require.NoError(t, err)

	chunk, err := luascript.Compile("len_test.lua", []byte(`
		return function(inv, emptyInv, plain, bad)
			local okPlain, errPlain = pcall(function() return #plain end)
			local okBad, errBad = pcall(function() return #bad end)
			return #inv, #emptyInv, okPlain, tostring(errPlain), okBad, tostring(errBad)
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	result, err := vm.Call(
		chunk,
		luascript.CallOptions{},
		inventoryType.New(&testInventory{owner: "hero", items: []string{"sword", "shield", "potion"}}),
		inventoryType.New(&testInventory{owner: "empty"}),
		plainType.New("x"),
		negativeLenType.New("bad"),
	)
	require.NoError(t, err)
	require.Len(t, result.Values, 6)
	assert.Equal(t, luascript.Int(3), result.Values[0])
	assert.Equal(t, luascript.Int(0), result.Values[1])
	assert.Equal(t, luascript.Bool(false), result.Values[2])
	errPlain, _ := result.Values[3].AsString()
	assert.Contains(t, errPlain, "length")
	assert.Equal(t, luascript.Bool(false), result.Values[4])
	errBad, _ := result.Values[5].AsString()
	assert.Contains(t, errBad, "negative")

	uncaughtChunk, err := luascript.Compile("bad_len_uncaught.lua", []byte(`
		return function(bad) return #bad end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	_, err = vm.Call(uncaughtChunk, luascript.CallOptions{}, negativeLenType.New("bad"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "negative")
}

func TestHandleIndexIntAndPrecedence(t *testing.T) {
	inventoryType := newTestInventoryType(t)

	var indexIntCalls []int64
	onlyIndexIntType, err := luascript.NewHandleType("IntOnly", luascript.HandleTypeOptions{
		Methods: map[string]luascript.HostFunc{
			"tag": func(_ *luascript.HostCall) ([]luascript.Value, error) {
				return []luascript.Value{luascript.String("int-only")}, nil
			},
		},
		IndexInt: func(call *luascript.HostCall, index int64) (luascript.Value, error) {
			indexIntCalls = append(indexIntCalls, index)
			values := call.Receiver().([]int64)
			if index < 1 || index > int64(len(values)) {
				return luascript.Nil(), nil
			}
			return luascript.Int(values[index-1]), nil
		},
	})
	require.NoError(t, err)

	chunk, err := luascript.Compile("index_int.lua", []byte(`
		return function(inv, nums)
			return
				inv[1],
				inv[2.0],
				inv[1.5],
				inv[99],
				inv.count,
				type(inv.owner),
				inv:owner(),
				nums[1],
				nums[2.0],
				nums[2.5],
				nums.missing,
				nums:tag()
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	result, err := vm.Call(
		chunk,
		luascript.CallOptions{},
		inventoryType.New(&testInventory{owner: "knight", items: []string{"lance", "helm"}}),
		onlyIndexIntType.New([]int64{10, 20, 30}),
	)
	require.NoError(t, err)
	require.Len(t, result.Values, 12)
	assert.Equal(t, luascript.String("lance"), result.Values[0])
	assert.Equal(t, luascript.String("helm"), result.Values[1])
	assert.True(t, result.Values[2].IsNil())
	assert.True(t, result.Values[3].IsNil())
	assert.Equal(t, luascript.Int(2), result.Values[4])
	assert.Equal(t, luascript.String("function"), result.Values[5])
	assert.Equal(t, luascript.String("knight"), result.Values[6])
	assert.Equal(t, luascript.Int(10), result.Values[7])
	assert.Equal(t, luascript.Int(20), result.Values[8])
	assert.True(t, result.Values[9].IsNil())
	assert.True(t, result.Values[10].IsNil())
	assert.Equal(t, luascript.String("int-only"), result.Values[11])
	assert.Equal(t, []int64{1, 2}, indexIntCalls)
}

func TestHandlePairsDeterminism(t *testing.T) {
	mapType, err := luascript.NewHandleType("SortedMap", luascript.HandleTypeOptions{
		Iterate: func(call *luascript.HostCall, previousKey luascript.Value) (luascript.Value, luascript.Value, error) {
			store := call.Receiver().(*testSortedMap)
			keys := store.sortedKeys()
			if previousKey.IsNil() {
				if len(keys) == 0 {
					return luascript.Nil(), luascript.Nil(), nil
				}
				first := keys[0]
				return luascript.String(first), luascript.Int(store.entries[first]), nil
			}
			prev, ok := previousKey.AsString()
			if !ok {
				return luascript.Nil(), luascript.Nil(), errors.New("expected string key")
			}
			for index, key := range keys {
				if key == prev {
					if index+1 >= len(keys) {
						return luascript.Nil(), luascript.Nil(), nil
					}
					next := keys[index+1]
					return luascript.String(next), luascript.Int(store.entries[next]), nil
				}
			}
			return luascript.Nil(), luascript.Nil(), nil
		},
	})
	require.NoError(t, err)

	chunk, err := luascript.Compile("pairs_det.lua", []byte(`
		return function(m)
			local first = {}
			for k, v in pairs(m) do
				first[#first + 1] = k .. "=" .. tostring(v)
			end
			local second = {}
			for k, v in pairs(m) do
				second[#second + 1] = k .. "=" .. tostring(v)
			end
			return table.concat(first, ","), table.concat(second, ",")
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	store := &testSortedMap{
		entries: map[string]int64{
			"zebra": 4,
			"alpha": 1,
			"gamma": 3,
			"beta":  2,
		},
	}

	vm1, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)
	res1, err := vm1.Call(chunk, luascript.CallOptions{}, mapType.New(store))
	require.NoError(t, err)

	vm2, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)
	res2, err := vm2.Call(chunk, luascript.CallOptions{}, mapType.New(store))
	require.NoError(t, err)

	expected := luascript.String("alpha=1,beta=2,gamma=3,zebra=4")
	assert.Equal(t, expected, res1.Values[0])
	assert.Equal(t, expected, res1.Values[1])
	assert.Equal(t, expected, res2.Values[0])
	assert.Equal(t, expected, res2.Values[1])
	assert.Equal(t, res1.Usage.ExecutionUnits, res2.Usage.ExecutionUnits)

	emptyRes, err := vm1.Call(chunk, luascript.CallOptions{}, mapType.New(&testSortedMap{}))
	require.NoError(t, err)
	assert.Equal(t, luascript.String(""), emptyRes.Values[0])
	assert.Equal(t, luascript.String(""), emptyRes.Values[1])
}

func TestHandleIPairsWalksDensePrefix(t *testing.T) {
	inventoryType := newTestInventoryType(t)

	chunk, err := luascript.Compile("ipairs_test.lua", []byte(`
		return function(inv)
			local out = {}
			for i, item in ipairs(inv) do
				out[#out + 1] = tostring(i) .. ":" .. item
			end
			return table.concat(out, ",")
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	dense, err := vm.Call(
		chunk,
		luascript.CallOptions{},
		inventoryType.New(&testInventory{items: []string{"a", "b", "c"}}),
	)
	require.NoError(t, err)
	assert.Equal(t, luascript.String("1:a,2:b,3:c"), dense.First())

	// Empty string in testInventory maps to nil, so ipairs stops before index 3.
	sparse, err := vm.Call(
		chunk,
		luascript.CallOptions{},
		inventoryType.New(&testInventory{items: []string{"a", "b", "", "d"}}),
	)
	require.NoError(t, err)
	assert.Equal(t, luascript.String("1:a,2:b"), sparse.First())
}

func TestHandleCollectionErrorsPanicsAndBudgets(t *testing.T) {
	lenSentinel := errors.New("len failed")
	indexIntSentinel := errors.New("index int failed")
	iterateSentinel := errors.New("iterate failed")

	type modeConfig struct {
		mode string
	}

	var retainedCall *luascript.HostCall

	collectionType, err := luascript.NewHandleType("FallibleCollection", luascript.HandleTypeOptions{
		IndexInt: func(call *luascript.HostCall, index int64) (luascript.Value, error) {
			raw, argErr := call.ArgHandle(0, "FallibleCollection")
			if argErr != nil {
				return luascript.Nil(), argErr
			}
			cfg := raw.(*modeConfig)
			switch cfg.mode {
			case "error":
				call.ChargeExecution(25)
				return luascript.Nil(), indexIntSentinel
			case "panic":
				panic("indexInt kaboom")
			case "burn_cpu":
				call.ChargeExecution(500)
				return luascript.Int(index), nil
			case "burn_mem":
				call.ChargeMemory(1 << 20)
				return luascript.Int(index), nil
			case "retain":
				retainedCall = call
				return luascript.Int(index * 10), nil
			default:
				return luascript.Int(index), nil
			}
		},
		Len: func(call *luascript.HostCall) (int64, error) {
			raw, argErr := call.ArgHandle(0, "FallibleCollection")
			if argErr != nil {
				return 0, argErr
			}
			cfg := raw.(*modeConfig)
			switch cfg.mode {
			case "error":
				call.ChargeExecution(25)
				return 0, lenSentinel
			case "panic":
				panic("len kaboom")
			case "burn_cpu":
				call.ChargeExecution(500)
				return 1, nil
			case "burn_mem":
				call.ChargeMemory(1 << 20)
				return 1, nil
			default:
				return 5, nil
			}
		},
		Iterate: func(call *luascript.HostCall, previousKey luascript.Value) (luascript.Value, luascript.Value, error) {
			raw, argErr := call.ArgHandle(0, "FallibleCollection")
			if argErr != nil {
				return luascript.Nil(), luascript.Nil(), argErr
			}
			cfg := raw.(*modeConfig)
			switch cfg.mode {
			case "error":
				call.ChargeExecution(25)
				return luascript.Nil(), luascript.Nil(), iterateSentinel
			case "panic":
				panic("iterate kaboom")
			case "burn_cpu":
				call.ChargeExecution(500)
				return luascript.Nil(), luascript.Nil(), nil
			case "burn_mem":
				call.ChargeMemory(1 << 20)
				return luascript.Nil(), luascript.Nil(), nil
			case "infinite":
				var next int64 = 1
				if !previousKey.IsNil() {
					prev, _ := previousKey.AsInt()
					next = prev + 1
				}
				return luascript.Int(next), luascript.Int(next), nil
			default:
				return luascript.Nil(), luascript.Nil(), nil
			}
		},
	})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	cases := []struct {
		name     string
		script   string
		pcallSrc string
		sentinel error
		panicVal string
	}{
		{
			name:     "Len",
			script:   `return function(h) return #h end`,
			pcallSrc: `return function(h) return pcall(function() return #h end) end`,
			sentinel: lenSentinel,
			panicVal: "len kaboom",
		},
		{
			name:     "IndexInt",
			script:   `return function(h) return h[1] end`,
			pcallSrc: `return function(h) return pcall(function() return h[1] end) end`,
			sentinel: indexIntSentinel,
			panicVal: "indexInt kaboom",
		},
		{
			name:     "Iterate",
			script:   `return function(h) for k, v in pairs(h) do return k, v end end`,
			pcallSrc: `return function(h) return pcall(function() for k, v in pairs(h) do return k, v end end) end`,
			sentinel: iterateSentinel,
			panicVal: "iterate kaboom",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			uncaughtChunk, err := luascript.Compile(testCase.name+"_uncaught.lua", []byte(testCase.script), luascript.CompileOptions{})
			require.NoError(t, err)
			caughtChunk, err := luascript.Compile(testCase.name+"_caught.lua", []byte(testCase.pcallSrc), luascript.CompileOptions{})
			require.NoError(t, err)

			// Uncaught error preserves identity, records CallbackErrors, and charges execution.
			res, err := vm.Call(uncaughtChunk, luascript.CallOptions{}, collectionType.New(&modeConfig{mode: "error"}))
			require.ErrorIs(t, err, testCase.sentinel)
			require.Len(t, res.CallbackErrors, 1)
			require.ErrorIs(t, res.CallbackErrors[0], testCase.sentinel)
			assert.GreaterOrEqual(t, res.Usage.ExecutionUnits, uint64(25))

			// Caught error via pcall still records CallbackErrors.
			res, err = vm.Call(caughtChunk, luascript.CallOptions{}, collectionType.New(&modeConfig{mode: "error"}))
			require.NoError(t, err)
			assert.Equal(t, luascript.Bool(false), res.First())
			require.Len(t, res.CallbackErrors, 1)
			require.ErrorIs(t, res.CallbackErrors[0], testCase.sentinel)
			assert.GreaterOrEqual(t, res.Usage.ExecutionUnits, uint64(25))

			// Panic inside callback is wrapped as PanicError.
			_, err = vm.Call(uncaughtChunk, luascript.CallOptions{}, collectionType.New(&modeConfig{mode: "panic"}))
			var panicErr *luascript.PanicError
			require.ErrorAs(t, err, &panicErr)
			assert.Equal(t, testCase.panicVal, panicErr.Value)

			// Execution quota exceeded is uncaught by pcall.
			cpuVM, err := luascript.NewVM(luascript.VMOptions{
				Limits: luascript.Limits{
					MaxSourceBytes:    1024,
					MaxExecutionUnits: 200,
					MaxMemoryBytes:    1 << 20,
				},
			})
			require.NoError(t, err)
			_, err = cpuVM.Call(caughtChunk, luascript.CallOptions{}, collectionType.New(&modeConfig{mode: "burn_cpu"}))
			require.ErrorIs(t, err, luascript.ErrExecutionLimitExceeded)

			// Memory quota exceeded is uncaught by pcall.
			memVM, err := luascript.NewVM(luascript.VMOptions{
				Limits: luascript.Limits{
					MaxSourceBytes:    1024,
					MaxExecutionUnits: 10000,
					MaxMemoryBytes:    64 * 1024,
				},
			})
			require.NoError(t, err)
			_, err = memVM.Call(caughtChunk, luascript.CallOptions{}, collectionType.New(&modeConfig{mode: "burn_mem"}))
			require.ErrorIs(t, err, luascript.ErrMemoryLimitExceeded)
		})
	}

	t.Run("quota exhaustion inside infinite Iterate terminates cleanly", func(t *testing.T) {
		loopChunk, err := luascript.Compile("infinite_pairs.lua", []byte(`
			return function(h)
				local sum = 0
				for _, v in pairs(h) do
					sum = sum + v
				end
				return sum
			end
		`), luascript.CompileOptions{})
		require.NoError(t, err)

		tightVM, err := luascript.NewVM(luascript.VMOptions{
			Limits: luascript.Limits{
				MaxSourceBytes:    1024,
				MaxExecutionUnits: 500,
				MaxMemoryBytes:    1 << 20,
			},
		})
		require.NoError(t, err)

		_, err = tightVM.Call(loopChunk, luascript.CallOptions{}, collectionType.New(&modeConfig{mode: "infinite"}))
		require.ErrorIs(t, err, luascript.ErrExecutionLimitExceeded)
	})

	t.Run("retained HostCall from IndexInt ignores late charges", func(t *testing.T) {
		chunk, err := luascript.Compile("retain_index_int.lua", []byte(`return function(h) return h[3] end`), luascript.CompileOptions{})
		require.NoError(t, err)
		res, err := vm.Call(chunk, luascript.CallOptions{}, collectionType.New(&modeConfig{mode: "retain"}))
		require.NoError(t, err)
		assert.Equal(t, luascript.Int(30), res.First())
		require.NotNil(t, retainedCall)
		retainedCall.ChargeExecution(1_000_000)
		retainedCall.ChargeMemory(1 << 30)
	})
}

func TestHandleCollectionStrictVM(t *testing.T) {
	inventoryType := newTestInventoryType(t)

	strictVM, err := luascript.NewStrictVM(luascript.VMOptions{})
	require.NoError(t, err)

	chunk, err := luascript.Compile("strict_collection.lua", []byte(`
		return function(inv)
			local collected = {}
			for k, v in pairs(inv) do
				collected[k] = v
			end
			local sum = 0
			for i, _ in ipairs(inv) do
				sum = sum + i
			end
			return #inv, inv[2], sum, collected
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	inv := &testInventory{owner: "ranger", items: []string{"bow", "quiver", "cloak"}}
	res, err := strictVM.Call(chunk, luascript.CallOptions{}, inventoryType.New(inv))
	require.NoError(t, err)
	require.Len(t, res.Values, 4)
	assert.Equal(t, luascript.Int(3), res.Values[0])
	assert.Equal(t, luascript.String("quiver"), res.Values[1])
	assert.Equal(t, luascript.Int(6), res.Values[2])
	items, ok := res.Values[3].AsList()
	require.True(t, ok)
	assert.Equal(t, []luascript.Value{
		luascript.String("bow"),
		luascript.String("quiver"),
		luascript.String("cloak"),
	}, items)

	// Passing an unsupported Lua function as previousKey to the iterator in strict mode fails cleanly.
	badKeyChunk, err := luascript.Compile("strict_bad_key.lua", []byte(`
		return function(inv)
			local iter, state = pairs(inv)
			return iter(state, function() end)
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	_, err = strictVM.Call(badKeyChunk, luascript.CallOptions{}, inventoryType.New(inv))
	require.Error(t, err)
	var argErr *luascript.HostArgumentError
	require.ErrorAs(t, err, &argErr)
	assert.Equal(t, 2, argErr.Index)
	assert.False(t, argErr.Caught)
}

func TestHandleIteratePreservesTableAndFuncKeyIdentity(t *testing.T) {
	firstKey := luascript.FrozenTable(map[string]luascript.Value{
		"name": luascript.String("alpha"),
	})
	secondKey := luascript.FrozenList([]luascript.Value{
		luascript.Int(10),
		luascript.Int(20),
	})
	thirdKey := luascript.Func("marker", func(_ *luascript.HostCall) ([]luascript.Value, error) {
		return []luascript.Value{luascript.String("ok")}, nil
	})

	type entry struct {
		key   luascript.Value
		value luascript.Value
	}
	entries := []entry{
		{key: firstKey, value: luascript.Int(100)},
		{key: secondKey, value: luascript.Int(200)},
		{key: thirdKey, value: luascript.Int(300)},
	}

	collectionType, err := luascript.NewHandleType("KeyedCollection", luascript.HandleTypeOptions{
		Iterate: func(_ *luascript.HostCall, previousKey luascript.Value) (luascript.Value, luascript.Value, error) {
			if previousKey.IsNil() {
				return entries[0].key, entries[0].value, nil
			}
			for index := 0; index < len(entries)-1; index++ {
				if previousKey == entries[index].key {
					return entries[index+1].key, entries[index+1].value, nil
				}
			}
			return luascript.Nil(), luascript.Nil(), nil
		},
	})
	require.NoError(t, err)

	chunk, err := luascript.Compile("table_keys_pairs.lua", []byte(`
		return function(collection)
			local count = 0
			local total = 0
			for key, value in pairs(collection) do
				count = count + 1
				total = total + value
			end
			return count, total
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	for _, strict := range []bool{false, true} {
		var instance *luascript.VM
		if strict {
			instance, err = luascript.NewStrictVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
		} else {
			instance, err = luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
		}
		require.NoError(t, err)

		res, callErr := instance.Call(chunk, luascript.CallOptions{}, collectionType.New(struct{}{}))
		require.NoError(t, callErr)
		require.Len(t, res.Values, 2)
		assert.Equal(t, luascript.Int(3), res.Values[0])
		assert.Equal(t, luascript.Int(600), res.Values[1])
	}
}

func TestHandleIteratePreservesHandleKeyIdentity(t *testing.T) {
	itemType, err := luascript.NewHandleType("ItemKey", luascript.HandleTypeOptions{})
	require.NoError(t, err)

	argHandle := itemType.New("id")
	firstKey := itemType.New("id")
	secondKey := itemType.New("second")

	collectionType, err := luascript.NewHandleType("HandleKeyedCollection", luascript.HandleTypeOptions{
		Iterate: func(_ *luascript.HostCall, previousKey luascript.Value) (luascript.Value, luascript.Value, error) {
			switch {
			case previousKey.IsNil():
				return firstKey, luascript.Int(10), nil
			case previousKey == firstKey:
				return secondKey, luascript.Int(20), nil
			default:
				return luascript.Nil(), luascript.Nil(), nil
			}
		},
	})
	require.NoError(t, err)

	chunk, err := luascript.Compile("handle_keys_pairs.lua", []byte(`
		return function(seed, collection)
			local count = 0
			local total = 0
			for key, value in pairs(collection) do
				count = count + 1
				total = total + value
			end
			return count, total
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
	require.NoError(t, err)

	res, err := instance.Call(chunk, luascript.CallOptions{}, argHandle, collectionType.New(struct{}{}))
	require.NoError(t, err)
	require.Len(t, res.Values, 2)
	assert.Equal(t, luascript.Int(2), res.Values[0])
	assert.Equal(t, luascript.Int(30), res.Values[1])
}

func TestHandleNestedPairsWithSharedHandleKeyIdentity(t *testing.T) {
	keyType, err := luascript.NewHandleType("SharedKey", luascript.HandleTypeOptions{})
	require.NoError(t, err)

	outerFirstKey := keyType.New("id")
	outerSecondKey := keyType.New("second")
	innerOnlyKey := keyType.New("id")

	outerType, err := luascript.NewHandleType("OuterCollection", luascript.HandleTypeOptions{
		Iterate: func(_ *luascript.HostCall, previousKey luascript.Value) (luascript.Value, luascript.Value, error) {
			switch {
			case previousKey.IsNil():
				return outerFirstKey, luascript.Int(10), nil
			case previousKey == outerFirstKey:
				return outerSecondKey, luascript.Int(20), nil
			default:
				return luascript.Nil(), luascript.Nil(), nil
			}
		},
	})
	require.NoError(t, err)

	innerType, err := luascript.NewHandleType("InnerCollection", luascript.HandleTypeOptions{
		Iterate: func(_ *luascript.HostCall, previousKey luascript.Value) (luascript.Value, luascript.Value, error) {
			if previousKey.IsNil() {
				return innerOnlyKey, luascript.Int(1), nil
			}
			return luascript.Nil(), luascript.Nil(), nil
		},
	})
	require.NoError(t, err)

	chunk, err := luascript.Compile("nested_pairs_shared_handle_key.lua", []byte(`
		return function(outer, inner)
			local outerCount = 0
			local total = 0
			for _, outerVal in pairs(outer) do
				outerCount = outerCount + 1
				for _, innerVal in pairs(inner) do
					total = total + outerVal + innerVal
				end
			end
			return outerCount, total
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
	require.NoError(t, err)

	res, err := instance.Call(chunk, luascript.CallOptions{}, outerType.New(struct{}{}), innerType.New(struct{}{}))
	require.NoError(t, err)
	require.Len(t, res.Values, 2)
	assert.Equal(t, luascript.Int(2), res.Values[0])
	assert.Equal(t, luascript.Int(32), res.Values[1])
}
