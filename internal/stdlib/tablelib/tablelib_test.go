package tablelib_test

import (
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	rt "github.com/cafecito-games/luascript/internal/runtime"
	"github.com/cafecito-games/luascript/internal/stdlib/base"
	"github.com/cafecito-games/luascript/internal/stdlib/tablelib"
	"github.com/cafecito-games/luascript/pkg/luascript"
)

func evalLua(t *testing.T, source string, limits ...luascript.Limits) luascript.EvalResult {
	t.Helper()
	chunk, err := luascript.Compile("tablelib_test.lua", []byte(source), luascript.CompileOptions{})
	require.NoError(t, err)

	options := luascript.VMOptions{}
	if len(limits) > 0 {
		options.Limits = limits[0]
	}
	vm, err := luascript.NewVM(options)
	require.NoError(t, err)

	result, err := vm.Eval(chunk, luascript.CallOptions{})
	require.NoError(t, err)
	return result
}

func evalLuaError(t *testing.T, source string, limits ...luascript.Limits) error {
	t.Helper()
	chunk, err := luascript.Compile("tablelib_test.lua", []byte(source), luascript.CompileOptions{})
	require.NoError(t, err)

	options := luascript.VMOptions{}
	if len(limits) > 0 {
		options.Limits = limits[0]
	}
	vm, err := luascript.NewVM(options)
	require.NoError(t, err)

	_, err = vm.Eval(chunk, luascript.CallOptions{})
	require.Error(t, err)
	return err
}

func TestInsertOverflowAndArity(t *testing.T) {
	result := evalLua(t, `
		local items = {10, 30}
		table.insert(items, 2, 20)
		table.insert(items, 40)
		table.insert(items, 1, 0)
		assert(#items == 5)
		assert(items[1] == 0 and items[2] == 10 and items[3] == 20 and items[4] == 30 and items[5] == 40)
		return true
	`)
	ok, valid := result.First().AsBool()
	require.True(t, valid)
	assert.True(t, ok)

	// 2-arg and 3-arg insert must reject math.maxinteger length without overflowing.
	err := evalLuaError(t, `
		local proxy = setmetatable({}, { __len = function() return math.maxinteger end })
		table.insert(proxy, "x")
	`)
	assert.Contains(t, err.Error(), "out of bounds")
	err = evalLuaError(t, `
		local proxy = setmetatable({}, { __len = function() return math.maxinteger end })
		table.insert(proxy, 1, "x")
	`)
	assert.Contains(t, err.Error(), "out of bounds")

	// Out-of-range positions in 3-arg insert.
	err = evalLuaError(t, `local items = {1, 2}; table.insert(items, 0, 99)`)
	assert.Contains(t, err.Error(), "#2 out of range")
	err = evalLuaError(t, `local items = {1, 2}; table.insert(items, -1, 99)`)
	assert.Contains(t, err.Error(), "#2 out of range")
	err = evalLuaError(t, `local items = {1, 2}; table.insert(items, 4, 99)`)
	assert.Contains(t, err.Error(), "#2 out of range")
	err = evalLuaError(t, `
		local proxy = setmetatable({}, { __len = function() return -5 end })
		table.insert(proxy, 1, "x")
	`)
	assert.Contains(t, err.Error(), "#2 out of range")

	// Extra and missing arguments.
	err = evalLuaError(t, `table.insert({}, 1, 2, 3)`)
	assert.Contains(t, err.Error(), "wrong number of arguments")
	err = evalLuaError(t, `table.insert({})`)
	assert.Contains(t, err.Error(), "wrong number of arguments")
	err = evalLuaError(t, `table.insert()`)
	assert.Contains(t, err.Error(), "bad argument #1")
}

func TestRemoveOverflowAndOptionalNil(t *testing.T) {
	result := evalLua(t, `
		local items = {"a", "b", "c"}
		assert(table.remove(items, nil) == "c")
		assert(#items == 2 and items[1] == "a" and items[2] == "b")
		assert(table.remove(items, 1) == "a")
		assert(#items == 1 and items[1] == "b")
		assert(table.remove({}, 0) == nil)
		assert(table.remove({}, 1) == nil)
		return true
	`)
	ok, valid := result.First().AsBool()
	require.True(t, valid)
	assert.True(t, ok)

	// tableLength + 1 must not wrap to math.mininteger when #t == math.maxinteger.
	err := evalLuaError(t, `
		local proxy = setmetatable({}, { __len = function() return math.maxinteger end })
		table.remove(proxy, math.mininteger)
	`)
	assert.Contains(t, err.Error(), "#2 out of range")
	err = evalLuaError(t, `table.remove({}, 2)`)
	assert.Contains(t, err.Error(), "#2 out of range")
}

func TestSortValidationAndInvalidComparators(t *testing.T) {
	// Argument #2 must be validated even when #t <= 1.
	err := evalLuaError(t, `table.sort({1}, 123)`)
	assert.Contains(t, err.Error(), "#2 must be a callable")
	err = evalLuaError(t, `table.sort({}, "not callable")`)
	assert.Contains(t, err.Error(), "#2 must be a callable")
	err = evalLuaError(t, `table.sort({1}, {})`)
	assert.Contains(t, err.Error(), "#2 must be a callable")
	err = evalLuaError(t, `table.sort({1}, setmetatable({}, { __call = {} }))`)
	assert.Contains(t, err.Error(), "#2 must be a callable")
	err = evalLuaError(t, `
		local cycle = {}
		cycle.__call = setmetatable({}, cycle)
		table.sort({1}, setmetatable({}, cycle))
	`)
	assert.Contains(t, err.Error(), "#2 must be a callable")

	// Explicit nil comparator and callable table with __call work.
	result := evalLua(t, `
		local single = {42}
		table.sort(single, nil)
		assert(single[1] == 42)

		local empty = {}
		table.sort(empty, nil)
		assert(#empty == 0)

		local descending = setmetatable({}, {
			__call = function(_, a, b) return a > b end,
		})
		local numbers = {3, 1, 4, 1, 5, 9, 2}
		table.sort(numbers, descending)
		assert(table.concat(numbers, ",") == "9,5,4,3,2,1,1")

		-- Nested table.sort using a callable-table comparator must not
		-- accumulate __call resolution depth across recursive sorts.
		local nestedDepth = 0
		local nestedComparator
		nestedComparator = setmetatable({}, {
			__call = function(_, a, b)
				if nestedDepth < 20 then
					nestedDepth = nestedDepth + 1
					local inner = {2, 1}
					table.sort(inner, nestedComparator)
					assert(inner[1] == 1 and inner[2] == 2)
				end
				return a < b
			end,
		})
		local outer = {2, 1}
		table.sort(outer, nestedComparator)
		assert(outer[1] == 1 and outer[2] == 2 and nestedDepth == 20)

		-- Two-element and three-element lists where a plain entry lacks __lt
		-- must still sort when other entries define __lt.
		local rankMeta = {
			__lt = function(x, y) return x.rank < y.rank end,
		}
		local plainEntry = { rank = 2 }
		local metaEntry = setmetatable({ rank = 1 }, rankMeta)
		local pair = { plainEntry, metaEntry }
		table.sort(pair)
		assert(pair[1].rank == 1 and pair[2].rank == 2)

		local triple = {
			setmetatable({ rank = 3 }, rankMeta),
			{ rank = 2 },
			setmetatable({ rank = 1 }, rankMeta),
		}
		table.sort(triple)
		assert(triple[1].rank == 1 and triple[2].rank == 2 and triple[3].rank == 3)
		return true
	`)
	ok, valid := result.First().AsBool()
	require.True(t, valid)
	assert.True(t, ok)

	// Non-strict-weak-ordering comparators must fail with "invalid order function for sorting"
	// when the partition guards detect an inconsistency.
	invalidCases := []string{
		`table.sort({1, 2}, function() return true end)`,
		`table.sort({1, 2, 3}, function() return true end)`,
		`table.sort({3, 1, 4, 1, 5}, function() return true end)`,
		`table.sort({1, 1}, function(a, b) return a <= b end)`,
		`table.sort({2, 1, 2}, function(a, b) return a <= b end)`,
		`table.sort({1, 2}, function(a, b) return a ~= b end)`,
		`table.sort({1, 2, 3}, function(a, b) return a ~= b end)`,
		`
			local mt = { __lt = function() return true end }
			local a = setmetatable({}, mt)
			local b = setmetatable({}, mt)
			local c = setmetatable({}, mt)
			table.sort({a, b, c})
		`,
	}
	for _, script := range invalidCases {
		err := evalLuaError(t, script)
		assert.Contains(t, err.Error(), "invalid order function for sorting", "script: %s", script)
	}

	// Reflexive <= / >= comparators on distinct elements sort successfully per Lua 5.5.
	reflexiveResult := evalLua(t, `
		local t1 = {2, 1}
		table.sort(t1, function(a, b) return a <= b end)
		assert(t1[1] == 1 and t1[2] == 2)

		local t2 = {3, 1, 2}
		table.sort(t2, function(a, b) return a <= b end)
		assert(t2[1] == 1 and t2[2] == 2 and t2[3] == 3)

		local t3 = {4, 2, 3, 1}
		table.sort(t3, function(a, b) return a <= b end)
		assert(t3[1] == 1 and t3[2] == 2 and t3[3] == 3 and t3[4] == 4)

		local t4 = {1, 2, 3}
		table.sort(t4, function(a, b) return a >= b end)
		assert(t4[1] == 3 and t4[2] == 2 and t4[3] == 1)

		local t5 = {}
		for i = 1, 20 do
			t5[i] = 21 - i
		end
		table.sort(t5, function(a, b) return a <= b end)
		for i = 1, 20 do
			assert(t5[i] == i)
		end
		return true
	`)
	reflexiveOK, reflexiveValid := reflexiveResult.First().AsBool()
	require.True(t, reflexiveValid)
	assert.True(t, reflexiveOK)
}

func TestSortCorrectnessAndQuota(t *testing.T) {
	result := evalLua(t, `
		-- Deterministic LCG input of 120 elements with duplicates.
		local values = {}
		local state = 1234567
		for i = 1, 120 do
			state = (state * 1103515245 + 12345) % 2147483648
			values[i] = state % 37
		end
		table.sort(values)
		for i = 2, #values do
			assert(values[i - 1] <= values[i])
		end

		-- All equal elements.
		local equals = {}
		for i = 1, 50 do equals[i] = 7 end
		table.sort(equals)
		assert(#equals == 50 and equals[1] == 7 and equals[50] == 7)

		-- Reverse sorted.
		local reverse = {}
		for i = 1, 64 do reverse[i] = 65 - i end
		table.sort(reverse)
		for i = 1, 64 do assert(reverse[i] == i) end

		-- Table with metatable (__index, __newindex, __len).
		local backing = {5, 2, 4, 1, 3}
		local proxy = setmetatable({}, {
			__len = function() return #backing end,
			__index = function(_, k) return backing[k] end,
			__newindex = function(_, k, v) backing[k] = v end,
		})
		table.sort(proxy)
		assert(table.concat(backing, ",") == "1,2,3,4,5")

		-- Dynamic setmetatable mid-sort must still be respected.
		local dynamic = {3, 1, 2}
		local switched = false
		table.sort(dynamic, function(a, b)
			if not switched then
				switched = true
				setmetatable(dynamic, {})
			end
			return a < b
		end)
		assert(table.concat(dynamic, ",") == "1,2,3")
		return true
	`, luascript.Limits{
		MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
		MaxExecutionUnits: 100_000,
		MaxMemoryBytes:    1 << 20,
	})
	ok, valid := result.First().AsBool()
	require.True(t, valid)
	assert.True(t, ok)

	// Frozen table cannot be sorted.
	chunk, err := luascript.Compile("frozen_sort.lua", []byte(`return function(items) table.sort(items) end`), luascript.CompileOptions{})
	require.NoError(t, err)
	vm, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)
	frozen := luascript.FrozenList([]luascript.Value{luascript.Int(2), luascript.Int(1)})
	_, err = vm.Call(chunk, luascript.CallOptions{}, frozen)
	require.Error(t, err)

	// Plain-table fast path must still enforce CPU quota.
	err = evalLuaError(t, `
		local items = {}
		for i = 1, 200 do items[i] = 201 - i end
		table.sort(items)
	`, luascript.Limits{
		MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
		MaxExecutionUnits: 1000,
		MaxMemoryBytes:    1 << 20,
	})
	require.ErrorIs(t, err, luascript.ErrExecutionLimitExceeded)

	// In-place sorting of a prebuilt table with index 5 in the hash part must
	// update existing slots without growing the array and exhausting tight memory.
	runtime := rt.New(io.Discard)
	base.Load(runtime, runtime.GlobalEnv())
	tablePkg := tablelib.Load(runtime)
	prebuilt := rt.NewTable()
	prebuilt.Set(rt.IntValue(5), rt.IntValue(0))
	for index := int64(1); index <= 4; index++ {
		prebuilt.Set(rt.IntValue(index), rt.IntValue(index))
	}
	sortFn := tablePkg.Get(rt.StringValue("sort"))
	_, err = runtime.MainThread().CallContext(rt.RuntimeContextDef{
		HardLimits: rt.RuntimeResources{
			Cpu:    10_000,
			Memory: 256,
		},
	}, func() error {
		_, callErr := rt.Call1(runtime.MainThread(), sortFn, rt.TableValue(prebuilt))
		return callErr
	})
	require.NoError(t, err)
	for index := int64(1); index <= 5; index++ {
		assert.Equal(t, index-1, prebuilt.Get(rt.IntValue(index)).AsInt())
	}
}

func TestUnpackBoundaryAndOptionalNil(t *testing.T) {
	result := evalLua(t, `
		local a, b, c = table.unpack({10, 20, 30}, nil, nil)
		assert(a == 10 and b == 20 and c == 30)

		local d, e = table.unpack({10, 20, 30}, nil, 2)
		assert(d == 10 and e == 20 and select("#", table.unpack({10, 20, 30}, nil, 2)) == 2)

		local f, g = table.unpack({10, 20, 30}, 2, nil)
		assert(f == 20 and g == 30 and select("#", table.unpack({10, 20, 30}, 2, nil)) == 2)

		local edge = { [math.maxinteger] = "end" }
		assert(table.unpack(edge, math.maxinteger, math.maxinteger) == "end")
		return true
	`)
	ok, valid := result.First().AsBool()
	require.True(t, valid)
	assert.True(t, ok)

	// Off-by-one boundary at math.maxinteger: [math.maxinteger - 1000000, math.maxinteger]
	// contains 1000001 elements and must be rejected.
	err := evalLuaError(t, `
		return table.unpack({}, math.maxinteger - 1000000, math.maxinteger)
	`)
	assert.Contains(t, err.Error(), "too many values to unpack")
}

func TestCreatePreallocationAndQuota(t *testing.T) {
	// table.create(1e9) must fail with memory limit exceeded before allocating.
	err := evalLuaError(t, `return table.create(1000000000)`)
	require.ErrorIs(t, err, luascript.ErrMemoryLimitExceeded)

	err = evalLuaError(t, `return table.create(0, 1000000000)`)
	require.ErrorIs(t, err, luascript.ErrMemoryLimitExceeded)

	// Bounds validation.
	err = evalLuaError(t, `return table.create(-1)`)
	assert.Contains(t, err.Error(), "#1 out of range")
	err = evalLuaError(t, `return table.create(0, -1)`)
	assert.Contains(t, err.Error(), "#2 out of range")
	err = evalLuaError(t, `return table.create(1 << 31)`)
	assert.Contains(t, err.Error(), "table overflow")
	err = evalLuaError(t, `return table.create(0, 1 << 31)`)
	assert.Contains(t, err.Error(), "table overflow")

	// Explicit nil for nrec and functional verification.
	result := evalLua(t, `
		local items = table.create(10, nil)
		assert(type(items) == "table" and #items == 0)
		for i = 1, 10 do items[i] = i * 2 end
		assert(#items == 10 and items[10] == 20)
		return true
	`)
	ok, valid := result.First().AsBool()
	require.True(t, valid)
	assert.True(t, ok)

	// Verify table.create actually preallocates and charges exact storage without double-charging.
	runtime := rt.New(io.Discard)
	base.Load(runtime, runtime.GlobalEnv())
	runtime.SetEnv(runtime.GlobalEnv(), "table", rt.TableValue(tablelib.Load(runtime)))

	limits := rt.RuntimeContextDef{
		HardLimits: rt.RuntimeResources{
			Cpu:    100_000,
			Memory: 1 << 20,
		},
	}

	var directMemory uint64
	_, err = runtime.MainThread().CallContext(limits, func() error {
		runtime.NewTableWithCapacity(64, 16)
		directMemory = runtime.UsedResources().Memory
		return nil
	})
	require.NoError(t, err)

	createFn := runtime.GlobalEnv().Get(rt.StringValue("table")).AsTable().Get(rt.StringValue("create"))
	var luaCreateMemory uint64
	_, err = runtime.MainThread().CallContext(limits, func() error {
		before := runtime.UsedResources().Memory
		term := rt.NewTerminationWith(nil, 1, false)
		if callErr := rt.Call(runtime.MainThread(), createFn, []rt.Value{rt.IntValue(64), rt.IntValue(16)}, term); callErr != nil {
			return callErr
		}
		luaCreateMemory = runtime.UsedResources().Memory - before
		return nil
	})
	require.NoError(t, err)
	assert.Greater(t, directMemory, rt.TableHeaderSize)
	assert.Equal(t, directMemory, luaCreateMemory, "table.create must charge exact preallocated storage without double-charging")

	// Large record hints within memory limits are capped to bounded preallocation
	// so repeated next(t, nil) calls cannot perform unmetered hash scans.
	largeLimits := rt.RuntimeContextDef{
		HardLimits: rt.RuntimeResources{
			Cpu:    5000,
			Memory: 16 << 20,
		},
	}
	var cappedCreateMemory uint64
	_, err = runtime.MainThread().CallContext(largeLimits, func() error {
		before := runtime.UsedResources().Memory
		term := rt.NewTerminationWith(nil, 1, false)
		if callErr := rt.Call(runtime.MainThread(), createFn, []rt.Value{rt.IntValue(0), rt.IntValue(131072)}, term); callErr != nil {
			return callErr
		}
		cappedCreateMemory = runtime.UsedResources().Memory - before
		return nil
	})
	require.NoError(t, err)

	var maxCapDirectMemory uint64
	_, err = runtime.MainThread().CallContext(largeLimits, func() error {
		runtime.NewTableWithCapacity(0, 64)
		maxCapDirectMemory = runtime.UsedResources().Memory
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, maxCapDirectMemory, cappedCreateMemory, "large table.create hints must cap empty hash preallocation")
}

func TestOptionalNilInConcatAndMove(t *testing.T) {
	result := evalLua(t, `
		local words = {"a", "b", "c"}
		assert(table.concat(words, nil, nil, nil) == "abc")
		assert(table.concat(words, "-", nil, 2) == "a-b")
		assert(table.concat(words, nil, 2, nil) == "bc")

		local items = {1, 2, 3, 4}
		local moved = table.move(items, 1, 2, 3, nil)
		assert(moved == items)
		assert(table.concat(items, ",") == "1,2,1,2")

		-- Same-index move with default or explicit nil destination must still
		-- execute indexed reads and writes on proxy tables.
		local proxy = setmetatable({}, {
			__index = function(_, key)
				if key == 1 then return 9 end
			end,
			__newindex = function(self, key, value)
				rawset(self, key, value)
			end,
		})
		assert(table.move(proxy, 1, 1, 1, nil) == proxy)
		assert(rawget(proxy, 1) == 9)

		local proxy2 = setmetatable({}, {
			__index = function(_, key)
				if key == 1 then return 11 end
			end,
			__newindex = function(self, key, value)
				rawset(self, key, value)
			end,
		})
		assert(table.move(proxy2, 1, 1, 1) == proxy2)
		assert(rawget(proxy2, 1) == 11)

		-- Overlapping move across distinct proxies sharing backing storage and __eq.
		local shared = {10, 20, 30}
		local sharedMeta = {
			__index = function(_, key) return shared[key] end,
			__newindex = function(_, key, value) shared[key] = value end,
			__eq = function() return true end,
		}
		local srcProxy = setmetatable({}, sharedMeta)
		local dstProxy = setmetatable({}, sharedMeta)
		assert(table.move(srcProxy, 1, 2, 2, dstProxy) == dstProxy)
		assert(shared[1] == 10 and shared[2] == 10 and shared[3] == 20)

		-- Equal-start overlapping move across shifted proxy views over shared storage.
		local shifted = {10, 20, 30}
		local function view(offset)
			return setmetatable({}, {
				__index = function(_, key) return shifted[key + offset] end,
				__newindex = function(_, key, value) shifted[key + offset] = value end,
			})
		end
		table.move(view(0), 1, 2, 1, view(1))
		assert(shifted[1] == 10 and shifted[2] == 10 and shifted[3] == 20)
		return true
	`)
	ok, valid := result.First().AsBool()
	require.True(t, valid)
	assert.True(t, ok)
}

func TestNonTableMetamethodObjects(t *testing.T) {
	runtime := rt.New(io.Discard)
	base.Load(runtime, runtime.GlobalEnv())
	tablePkg := tablelib.Load(runtime)
	runtime.SetEnv(runtime.GlobalEnv(), "table", rt.TableValue(tablePkg))

	backing := []rt.Value{rt.StringValue("c"), rt.StringValue("a"), rt.StringValue("b")}
	meta := rt.NewTable()
	runtime.SetEnvGoFunc(meta, "__len", func(thread *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
		return c.PushingNext1(thread.Runtime, rt.IntValue(int64(len(backing)))), nil
	}, 1, false, rt.NoYieldAcross)
	runtime.SetEnvGoFunc(meta, "__index", func(thread *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
		index, err := c.IntArg(1)
		if err != nil {
			return nil, err
		}
		if index < 1 || int(index) > len(backing) {
			return c.PushingNext1(thread.Runtime, rt.NilValue), nil
		}
		return c.PushingNext1(thread.Runtime, backing[index-1]), nil
	}, 2, false, rt.NoYieldAcross)
	runtime.SetEnvGoFunc(meta, "__newindex", func(thread *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
		index, err := c.IntArg(1)
		if err != nil {
			return nil, err
		}
		value := c.Arg(2)
		if value.IsNil() {
			if int(index) == len(backing) {
				backing = backing[:len(backing)-1]
			}
			return c.Next(), nil
		}
		for len(backing) < int(index) {
			backing = append(backing, rt.NilValue)
		}
		backing[index-1] = value
		return c.Next(), nil
	}, 3, false, rt.NoYieldAcross)

	userData := rt.NewUserData(struct{}{}, meta)
	userDataValue := rt.UserDataValue(userData)
	thread := runtime.MainThread()

	// table.sort on userdata with metamethods.
	_, err := rt.Call1(thread, tablePkg.Get(rt.StringValue("sort")), userDataValue)
	require.NoError(t, err)

	// table.concat on userdata with metamethods.
	concatResult, err := rt.Call1(thread, tablePkg.Get(rt.StringValue("concat")), userDataValue, rt.StringValue("-"))
	require.NoError(t, err)
	assert.Equal(t, "a-b-c", concatResult.AsString())

	// table.insert on userdata with metamethods.
	_, err = rt.Call1(thread, tablePkg.Get(rt.StringValue("insert")), userDataValue, rt.IntValue(2), rt.StringValue("x"))
	require.NoError(t, err)
	concatResult, err = rt.Call1(thread, tablePkg.Get(rt.StringValue("concat")), userDataValue, rt.StringValue("-"))
	require.NoError(t, err)
	assert.Equal(t, "a-x-b-c", concatResult.AsString())

	// table.remove on userdata with metamethods.
	removed, err := rt.Call1(thread, tablePkg.Get(rt.StringValue("remove")), userDataValue, rt.IntValue(2))
	require.NoError(t, err)
	assert.Equal(t, "x", removed.AsString())

	// table.unpack on userdata with metamethods.
	var unpacked [3]rt.Value
	term := rt.NewTermination(nil, unpacked[:], nil)
	err = rt.Call(thread, tablePkg.Get(rt.StringValue("unpack")), []rt.Value{userDataValue}, term)
	require.NoError(t, err)
	assert.Equal(t, "a", term.Get(0).AsString())
	assert.Equal(t, "b", term.Get(1).AsString())
	assert.Equal(t, "c", term.Get(2).AsString())

	// table.move from userdata into a plain table.
	destination := rt.NewTable()
	_, err = rt.Call1(thread, tablePkg.Get(rt.StringValue("move")), userDataValue, rt.IntValue(1), rt.IntValue(3), rt.IntValue(1), rt.TableValue(destination))
	require.NoError(t, err)
	assert.Equal(t, "a", destination.Get(rt.IntValue(1)).AsString())
	assert.Equal(t, "b", destination.Get(rt.IntValue(2)).AsString())
	assert.Equal(t, "c", destination.Get(rt.IntValue(3)).AsString())

	// Non-table without metamethods still fails cleanly.
	plainUserData := rt.UserDataValue(rt.NewUserData(struct{}{}, nil))
	_, err = rt.Call1(thread, tablePkg.Get(rt.StringValue("concat")), plainUserData)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "#1 must be a table")
}

func TestTableStringToNumberCPUQuota(t *testing.T) {
	padded := strings.Repeat(" ", 64*500) + "1"
	scripts := []string{
		`return function(s) return table.concat({"a", "b"}, ",", s, 2) end`,
		`return function(s) return table.concat({"a", "b"}, ",", 1, s) end`,
		`return function(s) local t = {"a"}; table.insert(t, s, "b") end`,
		`return function(s) local t = {"a"}; return table.move(t, s, 1, 1) end`,
		`return function(s) local t = {"a"}; return table.move(t, 1, s, 1) end`,
		`return function(s) local t = {"a"}; return table.move(t, 1, 1, s) end`,
		`return function(s) local t = {"a"}; return table.remove(t, s) end`,
		`return function(s) return table.unpack({"a", "b"}, s, 2) end`,
		`return function(s) return table.unpack({"a", "b"}, 1, s) end`,
		`return function(s) return table.create(s) end`,
		`return function(s) return table.create(0, s) end`,
	}
	for _, source := range scripts {
		chunk, err := luascript.Compile("quota.lua", []byte(source), luascript.CompileOptions{})
		require.NoError(t, err)

		vm, err := luascript.NewVM(luascript.VMOptions{
			Limits: luascript.Limits{
				MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
				MaxExecutionUnits: 200,
				MaxMemoryBytes:    1 << 20,
			},
		})
		require.NoError(t, err)

		_, err = vm.Call(chunk, luascript.CallOptions{}, luascript.String(padded))
		require.ErrorIs(t, err, luascript.ErrExecutionLimitExceeded, "expected CPU quota exceeded for %s", source)
	}
}

func TestConcatInvalidValueLargeNameAndPreSizing(t *testing.T) {
	// Invalid concat value with huge __name must report type name cleanly without OOM.
	tightLimits := luascript.Limits{
		MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
		MaxExecutionUnits: 500_000,
		MaxMemoryBytes:    32 * 1024,
	}
	err := evalLuaError(t, `
		local hugeName = string.rep("x", 18000)
		local bad = setmetatable({}, { __name = hugeName })
		return table.concat({ bad })
	`, tightLimits)
	assert.Contains(t, err.Error(), "invalid value (table) at index 1 in table for 'concat'")

	// Pre-sized plain-string concat fits cleanly and matches separator/range semantics,
	// while metatable __index is invoked once per index.
	res := evalLua(t, `
		local parts = {}
		for i = 1, 200 do
			parts[i] = "ab"
		end
		local joined = table.concat(parts, "-")
		assert(#joined == 200 * 2 + 199)
		assert(string.sub(joined, 1, 5) == "ab-ab")
		assert(table.concat({"", "", ""}, ",") == ",,")
		assert(table.concat({"only"}, ",") == "only")
		assert(table.concat({"a", 2, "c"}, ":") == "a:2:c")

		local calls = 0
		local proxy = setmetatable({}, {
			__len = function() return 3 end,
			__index = function(_, k)
				calls = calls + 1
				return "v" .. tostring(k)
			end,
		})
		assert(table.concat(proxy, ",") == "v1,v2,v3")
		assert(calls == 3)

		-- table.pack preallocates and preserves n and nil holes.
		local emptyPack = table.pack()
		assert(emptyPack.n == 0)
		local packed = table.pack("a", nil, "c", nil)
		assert(packed.n == 4 and packed[1] == "a" and packed[2] == nil and packed[3] == "c" and packed[4] == nil)
		return true
	`)
	ok, valid := res.First().AsBool()
	require.True(t, valid)
	assert.True(t, ok)

	// Pre-sized plain-string concat enforces memory limit before growing builder.
	memErr := evalLuaError(t, `
		local parts = {}
		local chunk = string.rep("a", 1000)
		for i = 1, 40 do
			parts[i] = chunk
		end
		return table.concat(parts)
	`, tightLimits)
	require.ErrorIs(t, memErr, luascript.ErrMemoryLimitExceeded)
}
