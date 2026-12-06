package luascript_test

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

func buildLongKeyFields(count int) map[string]luascript.Value {
	fields := make(map[string]luascript.Value, count)
	for index := range count {
		key := fmt.Sprintf("long_table_key_%02d", index)
		fields[key] = luascript.Int(int64(index + 1))
	}
	return fields
}

func TestMutableTablePrecomputedKeysAllocationsAndIndependence(t *testing.T) {
	const keyCount = 30
	fields := buildLongKeyFields(keyCount)
	reusedTable := luascript.Table(fields)

	chunk, err := luascript.Compile("mutable_two_copies.lua", []byte(`
		return function(first, second)
			local distinct = (first ~= second)
			local equal = true
			local sum = 0
			for key, value in pairs(first) do
				if second[key] ~= value then
					equal = false
				end
				sum = sum + value
			end
			first.long_table_key_00 = 9999
			local independent = (second.long_table_key_00 == 1)
			return distinct, equal, independent, sum
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	// Warm up once so the reused table precomputes its sorted keys.
	result, err := instance.Call(chunk, luascript.CallOptions{}, reusedTable, reusedTable)
	require.NoError(t, err)
	require.Len(t, result.Values, 4)

	distinct, ok := result.Values[0].AsBool()
	require.True(t, ok)
	assert.True(t, distinct, "converting a mutable table twice must produce distinct Lua tables")

	equal, ok := result.Values[1].AsBool()
	require.True(t, ok)
	assert.True(t, equal, "both converted tables must have equal contents")

	independent, ok := result.Values[2].AsBool()
	require.True(t, ok)
	assert.True(t, independent, "mutating one converted table must not affect the other")

	sum, ok := result.Values[3].AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(keyCount*(keyCount+1)/2), sum)

	const runs = 20
	reusedAllocs := testing.AllocsPerRun(runs, func() {
		if _, callErr := instance.Call(chunk, luascript.CallOptions{}, reusedTable, reusedTable); callErr != nil {
			t.Fatal(callErr)
		}
	})

	// Pre-build fresh tables so Table() map cloning is not counted inside AllocsPerRun.
	// Note that AllocsPerRun executes fn once for warmup plus runs times.
	freshTables := make([]luascript.Value, runs+1)
	for index := range freshTables {
		freshTables[index] = luascript.Table(fields)
	}
	freshIndex := 0
	firstConversionAllocs := testing.AllocsPerRun(runs, func() {
		table := freshTables[freshIndex]
		freshIndex++
		if _, callErr := instance.Call(chunk, luascript.CallOptions{}, table, table); callErr != nil {
			t.Fatal(callErr)
		}
	})

	t.Logf("allocs/run: reused=%.1f first_conversion=%.1f", reusedAllocs, firstConversionAllocs)
	assert.LessOrEqual(t, reusedAllocs+float64(keyCount), firstConversionAllocs,
		"reusing a mutable table with %d keys >7 bytes must avoid re-boxing keys on every conversion", keyCount)
}

func TestMutableTableIterationOrderAndUsageBaseline(t *testing.T) {
	mutableTable := luascript.Table(map[string]luascript.Value{
		"alpha_long_key":   luascript.Int(1),
		"beta":             luascript.Int(2),
		"gamma_long_key":   luascript.Int(3),
		"delta_7":          luascript.Int(4),
		"epsilon8":         luascript.Int(5),
		"zeta_nested_item": luascript.Table(map[string]luascript.Value{"inner_long_key": luascript.Int(42)}),
	})

	chunk, err := luascript.Compile("mutable_iter_usage.lua", []byte(`
		return function(tbl)
			local order = {}
			local total = 0
			for key, value in pairs(tbl) do
				order[#order + 1] = key
				if type(value) == "table" then
					total = total + value.inner_long_key
				else
					total = total + value
				end
			end
			return table.concat(order, ","), total
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	firstResult, err := instance.Call(chunk, luascript.CallOptions{}, mutableTable)
	require.NoError(t, err)
	secondResult, err := instance.Call(chunk, luascript.CallOptions{}, mutableTable)
	require.NoError(t, err)

	firstOrder, ok := firstResult.Values[0].AsString()
	require.True(t, ok)
	secondOrder, ok := secondResult.Values[0].AsString()
	require.True(t, ok)
	const (
		baselineOrder          = "zeta_nested_item,gamma_long_key,epsilon8,delta_7,beta,alpha_long_key"
		baselineExecutionUnits = uint64(197)
		baselineMemoryBytes    = uint64(3353)
	)
	assert.Equal(t, baselineOrder, firstOrder, "Lua pairs() iteration order must match baseline")
	assert.Equal(t, baselineOrder, secondOrder, "repeated conversions must preserve Lua pairs() iteration order")
	assert.Equal(t, baselineExecutionUnits, firstResult.Usage.ExecutionUnits, "ExecutionUnits must match baseline")
	assert.Equal(t, baselineMemoryBytes, firstResult.Usage.MemoryBytes, "MemoryBytes must match baseline")
	assert.Equal(t, firstResult.Usage, secondResult.Usage, "repeated conversions must report identical Usage")
	total, ok := firstResult.Values[1].AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(1+2+3+4+5+42), total)
}

func TestHandleMethodShortAndLongNamesDispatch(t *testing.T) {
	entityType, err := luascript.NewHandleType("CombatEntity", luascript.HandleTypeOptions{
		Methods: map[string]luascript.HostFunc{
			"hp": func(_ *luascript.HostCall) ([]luascript.Value, error) {
				return []luascript.Value{luascript.Int(100)}, nil
			},
			"is_dead": func(_ *luascript.HostCall) ([]luascript.Value, error) {
				return []luascript.Value{luascript.Bool(false)}, nil
			},
			"get_name": func(_ *luascript.HostCall) ([]luascript.Value, error) {
				return []luascript.Value{luascript.String("goblin")}, nil
			},
			"has_line_of_sight": func(_ *luascript.HostCall) ([]luascript.Value, error) {
				return []luascript.Value{luascript.Bool(true)}, nil
			},
		},
	})
	require.NoError(t, err)

	inlineHandle := luascript.Handle("LongInlineHandle", struct{}{}, map[string]luascript.HostFunc{
		"tag": func(_ *luascript.HostCall) ([]luascript.Value, error) {
			return []luascript.Value{luascript.String("short")}, nil
		},
		"describe_inline_handle": func(_ *luascript.HostCall) ([]luascript.Value, error) {
			return []luascript.Value{luascript.String("long")}, nil
		},
	})

	chunk, err := luascript.Compile("handle_methods.lua", []byte(`
		return function(entity, inline)
			return entity:hp(),
				entity:is_dead(),
				entity:get_name(),
				entity:has_line_of_sight(),
				getmetatable(entity),
				tostring(entity),
				inline:tag(),
				inline:describe_inline_handle(),
				getmetatable(inline)
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	result, err := instance.Call(chunk, luascript.CallOptions{}, entityType.New(struct{}{}), inlineHandle)
	require.NoError(t, err)
	require.Len(t, result.Values, 9)

	assert.Equal(t, luascript.Int(100), result.Values[0])
	assert.Equal(t, luascript.Bool(false), result.Values[1])
	assert.Equal(t, luascript.String("goblin"), result.Values[2])
	assert.Equal(t, luascript.Bool(true), result.Values[3])
	assert.Equal(t, luascript.String("CombatEntity"), result.Values[4])
	entityStr, ok := result.Values[5].AsString()
	require.True(t, ok)
	assert.True(t, strings.HasPrefix(entityStr, "CombatEntity: 0x"), "unexpected tostring output: %q", entityStr)
	assert.Equal(t, luascript.String("short"), result.Values[6])
	assert.Equal(t, luascript.String("long"), result.Values[7])
	assert.Equal(t, luascript.String("LongInlineHandle"), result.Values[8])
}

func TestShortStringBoundaryKeysResolve(t *testing.T) {
	boundaryTable := luascript.Table(map[string]luascript.Value{
		"":         luascript.Int(0),
		"a":        luascript.Int(1),
		"abcdefg":  luascript.Int(7),
		"abcdefgh": luascript.Int(8),
		"abcdefg0": luascript.Int(80),
		"key_007":  luascript.Int(700),
		"key_0008": luascript.Int(800),
	})

	boundaryHandleType, err := luascript.NewHandleType("Bound78", luascript.HandleTypeOptions{
		Methods: map[string]luascript.HostFunc{
			"abcdefg": func(_ *luascript.HostCall) ([]luascript.Value, error) {
				return []luascript.Value{luascript.Int(7)}, nil
			},
			"abcdefgh": func(_ *luascript.HostCall) ([]luascript.Value, error) {
				return []luascript.Value{luascript.Int(8)}, nil
			},
			"key_007": func(_ *luascript.HostCall) ([]luascript.Value, error) {
				return []luascript.Value{luascript.Int(700)}, nil
			},
			"key_0008": func(_ *luascript.HostCall) ([]luascript.Value, error) {
				return []luascript.Value{luascript.Int(800)}, nil
			},
		},
	})
	require.NoError(t, err)

	chunk, err := luascript.Compile("boundary_keys.lua", []byte(`
		return function(tbl, handle)
			return tbl[""],
				tbl["a"],
				tbl["abcdefg"],
				tbl["abcdefgh"],
				tbl["abcdefg0"],
				tbl["key_007"],
				tbl["key_0008"],
				handle:abcdefg(),
				handle:abcdefgh(),
				handle:key_007(),
				handle:key_0008()
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	handle := boundaryHandleType.New(struct{}{})
	for range 2 {
		result, callErr := instance.Call(chunk, luascript.CallOptions{}, boundaryTable, handle)
		require.NoError(t, callErr)
		assert.Equal(t, []luascript.Value{
			luascript.Int(0),
			luascript.Int(1),
			luascript.Int(7),
			luascript.Int(8),
			luascript.Int(80),
			luascript.Int(700),
			luascript.Int(800),
			luascript.Int(7),
			luascript.Int(8),
			luascript.Int(700),
			luascript.Int(800),
		}, result.Values)
	}
}

func TestMutableTableConcurrentConversion(t *testing.T) {
	const keyCount = 30
	sharedTable := luascript.Table(buildLongKeyFields(keyCount))

	chunk, err := luascript.Compile("concurrent_table.lua", []byte(`
		return function(tbl)
			local sum = 0
			for _, value in pairs(tbl) do
				sum = sum + value
			end
			return sum
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	const goroutines = 8
	const expectedSum = int64(keyCount * (keyCount + 1) / 2)

	var group sync.WaitGroup
	errorsCh := make(chan error, goroutines)
	for range goroutines {
		group.Go(func() {
			instance, vmErr := luascript.NewVM(luascript.VMOptions{})
			if vmErr != nil {
				errorsCh <- vmErr
				return
			}
			for range 5 {
				result, callErr := instance.Call(chunk, luascript.CallOptions{}, sharedTable)
				if callErr != nil {
					errorsCh <- callErr
					return
				}
				sum, ok := result.First().AsInt()
				if !ok || sum != expectedSum {
					errorsCh <- fmt.Errorf("got sum=%d ok=%v, want %d", sum, ok, expectedSum)
					return
				}
			}
		})
	}
	group.Wait()
	close(errorsCh)
	for workerErr := range errorsCh {
		require.NoError(t, workerErr)
	}
}
