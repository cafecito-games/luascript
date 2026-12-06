package luascript_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

func buildFrozenAbilities(count int) luascript.Value {
	abilities := make([]luascript.Value, count)
	for index := range count {
		abilities[index] = luascript.FrozenTable(map[string]luascript.Value{
			"id":       luascript.String(fmt.Sprintf("ability_%d", index+1)),
			"cooldown": luascript.Int(int64(index % 3)),
			"cost":     luascript.Int(int64(10 + index*5)),
			"damage":   luascript.Int(int64(25 + index*10)),
			"ready":    luascript.Bool(index%2 == 0),
		})
	}
	return luascript.FrozenList(abilities)
}

func buildMutableAbilities(count int) luascript.Value {
	abilities := make([]luascript.Value, count)
	for index := range count {
		abilities[index] = luascript.Table(map[string]luascript.Value{
			"id":       luascript.String(fmt.Sprintf("ability_%d", index+1)),
			"cooldown": luascript.Int(int64(index % 3)),
			"cost":     luascript.Int(int64(10 + index*5)),
			"damage":   luascript.Int(int64(25 + index*10)),
			"ready":    luascript.Bool(index%2 == 0),
		})
	}
	return luascript.List(abilities)
}

func TestConversionCacheAbilitiesLoopReusesFrozenList(t *testing.T) {
	const abilityCount = 8
	frozenAbilities := buildFrozenAbilities(abilityCount)
	mutableAbilities := buildMutableAbilities(abilityCount)

	var indexCalls int
	var currentAbilities luascript.Value
	contextType, err := luascript.NewHandleType("Context", luascript.HandleTypeOptions{
		Index: func(_ *luascript.HostCall, field string) (luascript.Value, error) {
			indexCalls++
			if field == "abilities" {
				return currentAbilities, nil
			}
			return luascript.Nil(), nil
		},
	})
	require.NoError(t, err)

	loopChunk, err := luascript.Compile("abilities_loop.lua", []byte(`
		return function(ctx)
			local total = 0
			local same = true
			local first = nil
			for index = 1, #ctx.abilities do
				local current = ctx.abilities
				if first == nil then
					first = current
				elseif current ~= first then
					same = false
				end
				local ability = current[index]
				if ability.ready then
					total = total + ability.damage
				end
			end
			return total, same
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	ctxHandle := contextType.New(struct{}{})

	currentAbilities = frozenAbilities
	indexCalls = 0
	frozenResult, err := instance.Call(loopChunk, luascript.CallOptions{}, ctxHandle)
	require.NoError(t, err)
	require.Len(t, frozenResult.Values, 2)
	total, ok := frozenResult.Values[0].AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(25+45+65+85), total)
	same, ok := frozenResult.Values[1].AsBool()
	require.True(t, ok)
	assert.True(t, same, "repeated reads of ctx.abilities must return the same Lua table")
	assert.Equal(t, abilityCount+1, indexCalls, "Index callback must still fire once for #ctx.abilities and once per iteration")

	currentAbilities = mutableAbilities
	indexCalls = 0
	mutableResult, err := instance.Call(loopChunk, luascript.CallOptions{}, ctxHandle)
	require.NoError(t, err)
	require.Len(t, mutableResult.Values, 2)
	mutableSame, ok := mutableResult.Values[1].AsBool()
	require.True(t, ok)
	assert.False(t, mutableSame, "mutable abilities must not be cached across reads")
	assert.Equal(t, abilityCount+1, indexCalls)
	assert.Less(t, frozenResult.Usage.MemoryBytes*2, mutableResult.Usage.MemoryBytes,
		"caching frozen abilities must avoid re-materializing the list on every loop iteration")
	assert.Less(t, frozenResult.Usage.ExecutionUnits, mutableResult.Usage.ExecutionUnits,
		"caching frozen abilities must reduce execution units compared to re-converting on each read")
}

func TestConversionCacheFrozenAndMutableFieldIdentity(t *testing.T) {
	frozenTable := luascript.FrozenTable(map[string]luascript.Value{
		"label": luascript.String("frozen"),
		"value": luascript.Int(7),
	})
	frozenList := luascript.FrozenList([]luascript.Value{
		luascript.Int(10),
		luascript.Int(20),
	})
	mutableTable := luascript.Table(map[string]luascript.Value{
		"value": luascript.Int(1),
	})
	mutableList := luascript.List([]luascript.Value{
		luascript.Int(1),
		luascript.Int(2),
	})

	contextType, err := luascript.NewHandleType("Context", luascript.HandleTypeOptions{
		Index: func(_ *luascript.HostCall, field string) (luascript.Value, error) {
			switch field {
			case "frozen_table":
				return frozenTable, nil
			case "frozen_list":
				return frozenList, nil
			case "mutable_table":
				return mutableTable, nil
			case "mutable_list":
				return mutableList, nil
			default:
				return luascript.Nil(), nil
			}
		},
	})
	require.NoError(t, err)

	chunk, err := luascript.Compile("field_identity.lua", []byte(`
		return function(ctx)
			local frozenTableSame = (ctx.frozen_table == ctx.frozen_table)
			local frozenListSame = (ctx.frozen_list == ctx.frozen_list)

			local mutableTableA = ctx.mutable_table
			local mutableTableB = ctx.mutable_table
			local mutableTableSame = (mutableTableA == mutableTableB)
			mutableTableA.value = 99
			local mutableTableIsolated = (mutableTableB.value == 1)

			local mutableListA = ctx.mutable_list
			local mutableListB = ctx.mutable_list
			local mutableListSame = (mutableListA == mutableListB)
			mutableListA[1] = 88
			local mutableListIsolated = (mutableListB[1] == 1)

			return frozenTableSame, frozenListSame, mutableTableSame, mutableTableIsolated, mutableListSame, mutableListIsolated
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	result, err := instance.Call(chunk, luascript.CallOptions{}, contextType.New(struct{}{}))
	require.NoError(t, err)
	require.Len(t, result.Values, 6)

	assertBool := func(index int, expected bool, message string) {
		t.Helper()
		got, ok := result.Values[index].AsBool()
		require.True(t, ok)
		assert.Equal(t, expected, got, message)
	}

	assertBool(0, true, "FrozenTable must return the same Lua table on repeated reads")
	assertBool(1, true, "FrozenList must return the same Lua table on repeated reads")
	assertBool(2, false, "mutable Table must produce distinct Lua tables on repeated reads")
	assertBool(3, true, "mutating one mutable Table reference must not affect another")
	assertBool(4, false, "mutable List must produce distinct Lua tables on repeated reads")
	assertBool(5, true, "mutating one mutable List reference must not affect another")
}

func TestConversionCacheEmptyFrozenTablesAndListsStayDistinct(t *testing.T) {
	emptyFrozenTable := luascript.FrozenTable(nil)
	emptyFrozenList := luascript.FrozenList(nil)

	contextType, err := luascript.NewHandleType("Context", luascript.HandleTypeOptions{
		Index: func(_ *luascript.HostCall, field string) (luascript.Value, error) {
			switch field {
			case "empty_table":
				return emptyFrozenTable, nil
			case "empty_list":
				return emptyFrozenList, nil
			default:
				return luascript.Nil(), nil
			}
		},
	})
	require.NoError(t, err)

	chunk, err := luascript.Compile("empty_frozen.lua", []byte(`
		return function(ctx, argTableA, argTableB, argListA, argListB)
			return ctx.empty_table == ctx.empty_table,
				ctx.empty_list == ctx.empty_list,
				argTableA == argTableB,
				argListA == argListB
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	result, err := instance.Call(
		chunk,
		luascript.CallOptions{},
		contextType.New(struct{}{}),
		emptyFrozenTable,
		luascript.FrozenTable(map[string]luascript.Value{}),
		emptyFrozenList,
		luascript.FrozenList([]luascript.Value{}),
	)
	require.NoError(t, err)
	require.Len(t, result.Values, 4)

	for index, val := range result.Values {
		equal, ok := val.AsBool()
		require.True(t, ok)
		assert.False(t, equal, "empty frozen table/list comparison #%d must be false", index)
	}
}

func TestConversionCacheHostFuncIdentityAndAccounting(t *testing.T) {
	var hostCalls int
	hostFn := luascript.Func("ping", func(call *luascript.HostCall) ([]luascript.Value, error) {
		hostCalls++
		call.ChargeExecution(50)
		return []luascript.Value{luascript.Int(int64(hostCalls))}, nil
	})
	frozenHolder := luascript.FrozenTable(map[string]luascript.Value{
		"ping": hostFn,
	})

	contextType, err := luascript.NewHandleType("Context", luascript.HandleTypeOptions{
		Index: func(_ *luascript.HostCall, field string) (luascript.Value, error) {
			switch field {
			case "ping":
				return hostFn, nil
			case "holder":
				return frozenHolder, nil
			default:
				return luascript.Nil(), nil
			}
		},
	})
	require.NoError(t, err)

	chunk, err := luascript.Compile("func_identity.lua", []byte(`
		return function(ctx)
			local fnA = ctx.ping
			local fnB = ctx.ping
			local fnFromFrozen = ctx.holder.ping
			local first = fnA()
			local second = fnB()
			local third = fnFromFrozen()
			return fnA == fnB, fnA == fnFromFrozen, first, second, third
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	result, err := instance.Call(chunk, luascript.CallOptions{}, contextType.New(struct{}{}))
	require.NoError(t, err)
	require.Len(t, result.Values, 5)

	sameDirect, ok := result.Values[0].AsBool()
	require.True(t, ok)
	assert.True(t, sameDirect, "KindFunc read twice must be identical in Lua")

	sameAcrossFrozen, ok := result.Values[1].AsBool()
	require.True(t, ok)
	assert.True(t, sameAcrossFrozen, "KindFunc inside FrozenTable must match direct KindFunc")

	first, _ := result.Values[2].AsInt()
	second, _ := result.Values[3].AsInt()
	third, _ := result.Values[4].AsInt()
	assert.Equal(t, int64(1), first)
	assert.Equal(t, int64(2), second)
	assert.Equal(t, int64(3), third)
	assert.Equal(t, 3, hostCalls)
	assert.GreaterOrEqual(t, result.Usage.ExecutionUnits, uint64(150),
		"every invocation of the cached host function must charge execution units")
}

func TestConversionCacheFrozenNestingKeepsMutableDistinct(t *testing.T) {
	sharedMutableTable := luascript.Table(map[string]luascript.Value{
		"count": luascript.Int(10),
	})
	sharedMutableList := luascript.List([]luascript.Value{
		luascript.Int(100),
	})
	frozenParent := luascript.FrozenTable(map[string]luascript.Value{
		"nested_table": sharedMutableTable,
		"nested_list":  sharedMutableList,
	})

	chunk, err := luascript.Compile("frozen_nesting.lua", []byte(`
		return function(frozenParent, directTable, directList)
			local tableDistinct = (frozenParent.nested_table ~= directTable)
			local listDistinct = (frozenParent.nested_list ~= directList)

			directTable.count = 42
			directList[1] = 200

			local frozenTableUnchanged = (frozenParent.nested_table.count == 10)
			local frozenListUnchanged = (frozenParent.nested_list[1] == 100)

			local tableWriteOk = pcall(function()
				frozenParent.nested_table.count = 99
			end)
			local listWriteOk = pcall(function()
				frozenParent.nested_list[1] = 999
			end)

			return tableDistinct, listDistinct, frozenTableUnchanged, frozenListUnchanged, tableWriteOk, listWriteOk
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	result, err := instance.Call(chunk, luascript.CallOptions{}, frozenParent, sharedMutableTable, sharedMutableList)
	require.NoError(t, err)
	require.Len(t, result.Values, 6)

	assertBool := func(index int, expected bool, message string) {
		t.Helper()
		got, ok := result.Values[index].AsBool()
		require.True(t, ok)
		assert.Equal(t, expected, got, message)
	}

	assertBool(0, true, "mutable Table nested inside FrozenTable must be distinct from direct mutable Table")
	assertBool(1, true, "mutable List nested inside FrozenTable must be distinct from direct mutable List")
	assertBool(2, true, "mutating direct Table must not affect frozen nested copy")
	assertBool(3, true, "mutating direct List must not affect frozen nested copy")
	assertBool(4, false, "frozen nested Table must reject mutation")
	assertBool(5, false, "frozen nested List must reject mutation")
}

func TestConversionCacheIsolatedAcrossCalls(t *testing.T) {
	abilities := buildFrozenAbilities(8)
	hostFn := luascript.Func("noop", func(_ *luascript.HostCall) ([]luascript.Value, error) {
		return []luascript.Value{luascript.Int(1)}, nil
	})
	payload := luascript.FrozenTable(map[string]luascript.Value{
		"abilities": abilities,
		"noop":      hostFn,
	})

	chunk, err := luascript.Compile("call_isolation.lua", []byte(`
		return function(data)
			return #data.abilities + data.noop()
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	firstResult, err := instance.Call(chunk, luascript.CallOptions{}, payload)
	require.NoError(t, err)

	secondResult, err := instance.Call(chunk, luascript.CallOptions{}, payload)
	require.NoError(t, err)

	assert.Equal(t, firstResult.Usage.MemoryBytes, secondResult.Usage.MemoryBytes,
		"second Call must materialize fresh runtime values and charge identical memory")
	assert.Equal(t, firstResult.Usage.ExecutionUnits, secondResult.Usage.ExecutionUnits,
		"second Call must materialize fresh runtime values and charge identical execution units")

	// Prove the second call cannot reuse the first call's cached table by resetting
	// with a memory budget smaller than the first call's required memory.
	tightLimits := luascript.DefaultLimits()
	tightLimits.MaxMemoryBytes = firstResult.Usage.MemoryBytes / 2
	require.NoError(t, instance.Reset(tightLimits))

	_, err = instance.Call(chunk, luascript.CallOptions{}, payload)
	require.ErrorIs(t, err, luascript.ErrMemoryLimitExceeded)
}

func TestConversionCacheDoesNotCacheConversionErrors(t *testing.T) {
	deep := luascript.Int(1)
	for range 100 {
		deep = luascript.FrozenTable(map[string]luascript.Value{
			"next": deep,
		})
	}

	contextType, err := luascript.NewHandleType("Context", luascript.HandleTypeOptions{
		Index: func(_ *luascript.HostCall, field string) (luascript.Value, error) {
			if field == "deep" {
				return deep, nil
			}
			return luascript.Nil(), nil
		},
	})
	require.NoError(t, err)

	chunk, err := luascript.Compile("error_not_cached.lua", []byte(`
		return function(ctx)
			local ok1 = pcall(function() return ctx.deep end)
			local ok2 = pcall(function() return ctx.deep end)
			return ok1, ok2
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	result, err := instance.Call(chunk, luascript.CallOptions{}, contextType.New(struct{}{}))
	require.NoError(t, err)
	require.Len(t, result.Values, 2)

	ok1, valid := result.Values[0].AsBool()
	require.True(t, valid)
	ok2, valid := result.Values[1].AsBool()
	require.True(t, valid)
	assert.False(t, ok1)
	assert.False(t, ok2)
}

func TestConversionCacheRespectsNestingLimit(t *testing.T) {
	leaf := luascript.FrozenTable(map[string]luascript.Value{
		"value": luascript.Int(7),
	})
	deepTable := leaf
	for range 32 {
		deepTable = luascript.FrozenTable(map[string]luascript.Value{
			"child": deepTable,
		})
	}

	leafList := luascript.FrozenList([]luascript.Value{luascript.Int(7)})
	deepList := leafList
	for range 32 {
		deepList = luascript.FrozenList([]luascript.Value{deepList})
	}

	chunk, err := luascript.Compile("nesting_cache.lua", []byte(`
		return function(seed, deep)
			return true
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
	require.NoError(t, err)

	_, err = instance.Call(chunk, luascript.CallOptions{}, leaf, deepTable)
	require.ErrorIs(t, err, luascript.ErrNestingTooDeep)

	_, err = instance.Call(chunk, luascript.CallOptions{}, leafList, deepList)
	require.ErrorIs(t, err, luascript.ErrNestingTooDeep)
}

func TestConversionCacheDoesNotAliasMutableTableInFrozenListStrictRoundTrip(t *testing.T) {
	row := luascript.Table(map[string]luascript.Value{
		"name": luascript.String("alpha"),
	})
	rows := luascript.FrozenList([]luascript.Value{row, row})

	chunk, err := luascript.Compile("strict_roundtrip.lua", []byte(`
		return function(list)
			return list, list[1] == list[2]
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	strictVM, err := luascript.NewStrictVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
	require.NoError(t, err)

	res, err := strictVM.Call(chunk, luascript.CallOptions{}, rows)
	require.NoError(t, err)
	require.Len(t, res.Values, 2)
	assert.Equal(t, luascript.Bool(false), res.Values[1])

	decoded, ok := res.Values[0].AsList()
	require.True(t, ok)
	require.Len(t, decoded, 2)
}

func BenchmarkConversionCacheAbilitiesLoop(b *testing.B) {
	chunk, err := luascript.Compile("bench_abilities_loop.lua", []byte(`
		return function(ctx)
			local best = 0
			for index = 1, #ctx.abilities do
				local ability = ctx.abilities[index]
				if ability.ready and ability.damage > best then
					best = ability.damage
				end
			end
			return best
		end
	`), luascript.CompileOptions{})
	if err != nil {
		b.Fatal(err)
	}

	for _, abilityCount := range []int{4, 16} {
		b.Run(fmt.Sprintf("%d_abilities", abilityCount), func(b *testing.B) {
			abilities := buildFrozenAbilities(abilityCount)
			contextType, typeErr := luascript.NewHandleType("Context", luascript.HandleTypeOptions{
				Index: func(_ *luascript.HostCall, field string) (luascript.Value, error) {
					if field == "abilities" {
						return abilities, nil
					}
					return luascript.Nil(), nil
				},
			})
			if typeErr != nil {
				b.Fatal(typeErr)
			}

			instance, vmErr := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
			if vmErr != nil {
				b.Fatal(vmErr)
			}
			ctxHandle := contextType.New(struct{}{})

			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				if _, callErr := instance.Call(chunk, luascript.CallOptions{}, ctxHandle); callErr != nil {
					b.Fatal(callErr)
				}
			}
		})
	}
}
