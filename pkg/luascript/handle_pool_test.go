package luascript_test

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
	"weak"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

func TestVMNewHandleNilSafety(t *testing.T) {
	mobType := newTestMobType(t)
	var nilVM *luascript.VM
	assert.True(t, nilVM.NewHandle(mobType, &testMob{id: "a"}).IsNil())

	vm, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)
	assert.True(t, vm.NewHandle(nil, &testMob{id: "a"}).IsNil())
}

func TestVMNewHandleIdentitySameAndDifferentReceivers(t *testing.T) {
	mobType := newTestMobType(t)
	otherType, err := luascript.NewHandleType("OtherMob", luascript.HandleTypeOptions{})
	require.NoError(t, err)

	mobA := &testMob{id: "a", hp: 10}
	mobB := &testMob{id: "b", hp: 20}

	chunk, err := luascript.Compile("pooled_identity.lua", []byte(`
		return function(a1, a2, aUnpooled, b, other)
			local lookup = {}
			lookup[a1] = "found-a"
			lookup[b] = "found-b"
			return
				a1 == a2,
				rawequal(a1, a2),
				a1 == aUnpooled,
				a1 == b,
				a1 == other,
				lookup[a2],
				lookup[aUnpooled],
				lookup[b],
				a1:id(),
				b:id()
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	for range 3 {
		result, callErr := vm.Call(
			chunk,
			luascript.CallOptions{},
			vm.NewHandle(mobType, mobA),
			vm.NewHandle(mobType, mobA),
			mobType.New(mobA),
			vm.NewHandle(mobType, mobB),
			vm.NewHandle(otherType, mobA),
		)
		require.NoError(t, callErr)
		require.Len(t, result.Values, 10)
		assert.Equal(t, luascript.Bool(true), result.Values[0])
		assert.Equal(t, luascript.Bool(true), result.Values[1])
		assert.Equal(t, luascript.Bool(true), result.Values[2])
		assert.Equal(t, luascript.Bool(false), result.Values[3])
		assert.Equal(t, luascript.Bool(false), result.Values[4])
		assert.Equal(t, luascript.String("found-a"), result.Values[5])
		assert.Equal(t, luascript.String("found-a"), result.Values[6])
		assert.Equal(t, luascript.String("found-b"), result.Values[7])
		assert.Equal(t, luascript.String("a"), result.Values[8])
		assert.Equal(t, luascript.String("b"), result.Values[9])
	}
}

func TestVMNewHandleNonComparableReceivers(t *testing.T) {
	boxType, err := luascript.NewHandleType("Box", luascript.HandleTypeOptions{
		Methods: map[string]luascript.HostFunc{
			"kind": func(call *luascript.HostCall) ([]luascript.Value, error) {
				switch call.Receiver().(type) {
				case []int:
					return []luascript.Value{luascript.String("slice")}, nil
				case map[string]int:
					return []luascript.Value{luascript.String("map")}, nil
				case func() int:
					return []luascript.Value{luascript.String("func")}, nil
				default:
					return []luascript.Value{luascript.String("other")}, nil
				}
			},
		},
	})
	require.NoError(t, err)

	chunk, err := luascript.Compile("noncomp_pooled.lua", []byte(`
		return function(s1, s2, sOther, m1, m2, mOther, f1, f2, fOther)
			return
				s1 == s2, s1 == sOther, s1:kind(),
				m1 == m2, m1 == mOther, m1:kind(),
				f1 == f2, f1 == fOther, f1:kind()
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	for range 3 {
		sliceHandle := vm.NewHandle(boxType, []int{1, 2, 3})
		sliceOther := vm.NewHandle(boxType, []int{1, 2, 3})
		mapHandle := vm.NewHandle(boxType, map[string]int{"a": 1})
		mapOther := vm.NewHandle(boxType, map[string]int{"a": 1})
		funcHandle := vm.NewHandle(boxType, func() int { return 1 })
		funcOther := vm.NewHandle(boxType, func() int { return 1 })

		// Values wrapping non-comparable receivers remain comparable in Go.
		valueSet := map[luascript.Value]bool{
			sliceHandle: true,
			mapHandle:   true,
			funcHandle:  true,
		}
		assert.True(t, valueSet[sliceHandle])
		assert.True(t, valueSet[mapHandle])
		assert.True(t, valueSet[funcHandle])

		result, callErr := vm.Call(
			chunk,
			luascript.CallOptions{},
			sliceHandle, sliceHandle, sliceOther,
			mapHandle, mapHandle, mapOther,
			funcHandle, funcHandle, funcOther,
		)
		require.NoError(t, callErr)
		require.Len(t, result.Values, 9)
		assert.Equal(t, luascript.Bool(true), result.Values[0])
		assert.Equal(t, luascript.Bool(false), result.Values[1])
		assert.Equal(t, luascript.String("slice"), result.Values[2])
		assert.Equal(t, luascript.Bool(true), result.Values[3])
		assert.Equal(t, luascript.Bool(false), result.Values[4])
		assert.Equal(t, luascript.String("map"), result.Values[5])
		assert.Equal(t, luascript.Bool(true), result.Values[6])
		assert.Equal(t, luascript.Bool(false), result.Values[7])
		assert.Equal(t, luascript.String("func"), result.Values[8])
	}
}

func TestVMNewHandleUsageAndObjectIDIdenticalAcrossCalls(t *testing.T) {
	mobType := newTestMobType(t)
	chunk, err := luascript.Compile("usage_check.lua", []byte(`
		return function(a, b)
			return a:id() .. "|" .. b:id() .. "|" .. tostring(a) .. "|" .. tostring(b) .. "|" .. tostring(a == b)
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	pooledVM, err := luascript.NewStrictVM(luascript.VMOptions{})
	require.NoError(t, err)
	unpooledVM, err := luascript.NewStrictVM(luascript.VMOptions{})
	require.NoError(t, err)

	mob1 := &testMob{id: "one", hp: 10}
	mob2 := &testMob{id: "two", hp: 20}

	firstPooled, err := pooledVM.Call(chunk, luascript.CallOptions{}, pooledVM.NewHandle(mobType, mob1), pooledVM.NewHandle(mobType, mob2))
	require.NoError(t, err)
	secondPooled, err := pooledVM.Call(chunk, luascript.CallOptions{}, pooledVM.NewHandle(mobType, mob1), pooledVM.NewHandle(mobType, mob2))
	require.NoError(t, err)
	thirdPooled, err := pooledVM.Call(chunk, luascript.CallOptions{}, pooledVM.NewHandle(mobType, mob1), pooledVM.NewHandle(mobType, mob2))
	require.NoError(t, err)

	require.NoError(t, pooledVM.Reset(luascript.Limits{}))
	afterReset, err := pooledVM.Call(chunk, luascript.CallOptions{}, pooledVM.NewHandle(mobType, mob1), pooledVM.NewHandle(mobType, mob2))
	require.NoError(t, err)

	firstUnpooled, err := unpooledVM.Call(chunk, luascript.CallOptions{}, mobType.New(mob1), mobType.New(mob2))
	require.NoError(t, err)
	secondUnpooled, err := unpooledVM.Call(chunk, luascript.CallOptions{}, mobType.New(mob1), mobType.New(mob2))
	require.NoError(t, err)

	assert.Equal(t, firstUnpooled.Usage, firstPooled.Usage)
	assert.Equal(t, secondUnpooled.Usage, secondPooled.Usage)
	assert.Equal(t, secondPooled.Usage, thirdPooled.Usage)
	assert.Equal(t, secondPooled.Usage, afterReset.Usage)
	assert.Equal(t, firstPooled.Values, secondPooled.Values)
	assert.Equal(t, firstPooled.Values, thirdPooled.Values)
	assert.Equal(t, firstPooled.Values, afterReset.Values)
	assert.Equal(t, firstPooled.Values, firstUnpooled.Values)
}

func TestVMNewHandleRetainedAcrossCallsFailsLoudly(t *testing.T) {
	mobType := newTestMobType(t)
	mobA := &testMob{id: "alpha", hp: 10}
	mobB := &testMob{id: "beta", hp: 20}

	idChunk, err := luascript.Compile("id.lua", []byte(`
		return function(mob)
			return mob:id()
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	globalChunk, err := luascript.Compile("global.lua", []byte(`
		return mob:id()
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	t.Run("retained argument fails before and after slot reuse", func(t *testing.T) {
		stale := vm.NewHandle(mobType, mobA)
		res, callErr := vm.Call(idChunk, luascript.CallOptions{}, stale)
		require.NoError(t, callErr)
		assert.Equal(t, luascript.String("alpha"), res.First())

		// AsHandle reports invalid after call completion.
		_, ok := stale.AsHandle()
		assert.False(t, ok)

		// Reusing the stale handle directly fails with ErrStaleHandle.
		_, callErr = vm.Call(idChunk, luascript.CallOptions{}, stale)
		require.ErrorIs(t, callErr, luascript.ErrStaleHandle)

		// Even after the pool slot is rebound to a new receiver, the stale Value
		// still fails loudly instead of reading mobB.
		fresh := vm.NewHandle(mobType, mobB)
		assert.NotEqual(t, stale, fresh)
		_, ok = stale.AsHandle()
		assert.False(t, ok)

		_, callErr = vm.Call(idChunk, luascript.CallOptions{}, stale)
		require.ErrorIs(t, callErr, luascript.ErrStaleHandle)

		// A fresh handle works normally on the next call.
		res, callErr = vm.Call(idChunk, luascript.CallOptions{}, vm.NewHandle(mobType, mobB))
		require.NoError(t, callErr)
		assert.Equal(t, luascript.String("beta"), res.First())
	})

	t.Run("retained global fails loudly", func(t *testing.T) {
		stale := vm.NewHandle(mobType, mobA)
		res, callErr := vm.Eval(globalChunk, luascript.CallOptions{
			Globals: map[string]luascript.Value{"mob": stale},
		})
		require.NoError(t, callErr)
		assert.Equal(t, luascript.String("alpha"), res.First())

		_, callErr = vm.Eval(globalChunk, luascript.CallOptions{
			Globals: map[string]luascript.Value{"mob": stale},
		})
		require.ErrorIs(t, callErr, luascript.ErrStaleHandle)
	})

	t.Run("retained handle returned from HostFunc fails loudly", func(t *testing.T) {
		stale := vm.NewHandle(mobType, mobA)
		_, callErr := vm.Call(idChunk, luascript.CallOptions{}, stale)
		require.NoError(t, callErr)

		getter := luascript.Func("get_stale", func(*luascript.HostCall) ([]luascript.Value, error) {
			return []luascript.Value{stale}, nil
		})
		chunk, compileErr := luascript.Compile("cb_stale.lua", []byte(`return get_stale()`), luascript.CompileOptions{})
		require.NoError(t, compileErr)

		_, callErr = vm.Eval(chunk, luascript.CallOptions{
			Globals: map[string]luascript.Value{"get_stale": getter},
		})
		require.ErrorIs(t, callErr, luascript.ErrStaleHandle)
	})

	t.Run("handle used on a different VM fails loudly", func(t *testing.T) {
		otherVM, vmErr := luascript.NewVM(luascript.VMOptions{})
		require.NoError(t, vmErr)

		fromFirst := vm.NewHandle(mobType, mobA)
		_, callErr := otherVM.Call(idChunk, luascript.CallOptions{}, fromFirst)
		require.ErrorIs(t, callErr, luascript.ErrStaleHandle)

		// Clean up the pending slot on vm via Reset.
		require.NoError(t, vm.Reset(luascript.Limits{}))
		_, callErr = vm.Call(idChunk, luascript.CallOptions{}, fromFirst)
		require.ErrorIs(t, callErr, luascript.ErrStaleHandle)
	})

	t.Run("returned pooled handle is detached in EvalResult and RuntimeError", func(t *testing.T) {
		echoChunk, compileErr := luascript.Compile("echo.lua", []byte(`return function(h) return h end`), luascript.CompileOptions{})
		require.NoError(t, compileErr)

		input := vm.NewHandle(mobType, mobA)
		res, callErr := vm.Call(echoChunk, luascript.CallOptions{}, input)
		require.NoError(t, callErr)

		// Input handle is now stale, while the returned Value is detached and valid.
		_, inputValid := input.AsHandle()
		assert.False(t, inputValid)

		returnedHandle, returnedValid := res.First().AsHandle()
		require.True(t, returnedValid)
		assert.Equal(t, "Mob", returnedHandle.Type)
		assert.Same(t, mobA, returnedHandle.Value)

		// Raising a pooled handle as a Lua error detaches RuntimeError.Value.
		errChunk, compileErr := luascript.Compile("err_handle.lua", []byte(`return function(h) error(h) end`), luascript.CompileOptions{})
		require.NoError(t, compileErr)

		_, callErr = vm.Call(errChunk, luascript.CallOptions{}, vm.NewHandle(mobType, mobB))
		var runtimeErr *luascript.RuntimeError
		require.ErrorAs(t, callErr, &runtimeErr)
		errHandle, errHandleValid := runtimeErr.Value.AsHandle()
		require.True(t, errHandleValid)
		assert.Equal(t, "Mob", errHandle.Type)
		assert.Same(t, mobB, errHandle.Value)
	})

	t.Run("resumable call keeps handle valid across Resume slices then invalidates", func(t *testing.T) {
		resumableVM, vmErr := luascript.NewVM(luascript.VMOptions{
			Limits: luascript.Limits{
				MaxSourceBytes:    4096,
				MaxExecutionUnits: 50,
				MaxMemoryBytes:    1 << 20,
			},
		})
		require.NoError(t, vmErr)

		loopChunk, compileErr := luascript.Compile("resume_handle.lua", []byte(`
			return function(mob)
				local sum = 0
				for i = 1, 20 do
					sum = sum + i
				end
				return mob:id(), sum
			end
		`), luascript.CompileOptions{})
		require.NoError(t, compileErr)

		pooled := resumableVM.NewHandle(mobType, mobA)
		_, suspended, callErr := resumableVM.StartCall(loopChunk, luascript.CallOptions{}, pooled)
		require.NoError(t, callErr)
		require.NotNil(t, suspended)

		var finalResult luascript.EvalResult
		for {
			var done bool
			finalResult, done, callErr = suspended.Resume(luascript.ResumeOptions{ExecutionUnits: 50})
			require.NoError(t, callErr)
			if done {
				break
			}
		}
		assert.Equal(t, luascript.String("alpha"), finalResult.Values[0])
		assert.Equal(t, luascript.Int(210), finalResult.Values[1])

		_, ok := pooled.AsHandle()
		assert.False(t, ok)
		_, callErr = resumableVM.Call(idChunk, luascript.CallOptions{}, pooled)
		require.ErrorIs(t, callErr, luascript.ErrStaleHandle)
	})
}

func TestVMNewHandleDoesNotPinReceiverAfterCall(t *testing.T) {
	mobType := newTestMobType(t)
	chunk, err := luascript.Compile("nop.lua", []byte(`
		return function(mob)
			return mob:id()
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	var weakRef weak.Pointer[testMob]
	func() {
		mob := &testMob{id: "ephemeral", hp: 42}
		weakRef = weak.Make(mob)
		res, callErr := vm.Call(chunk, luascript.CallOptions{}, vm.NewHandle(mobType, mob))
		require.NoError(t, callErr)
		assert.Equal(t, luascript.String("ephemeral"), res.First())
	}()

	for range 10 {
		runtime.GC()
		if weakRef.Value() == nil {
			break
		}
	}
	assert.Nil(t, weakRef.Value(), "released handle pool slot must not pin receiver past the call")
	runtime.KeepAlive(vm)
}

func buildFixedArgHandleChunk(tb testing.TB, count int) *luascript.Chunk {
	tb.Helper()
	params := make([]string, count)
	for index := range count {
		params[index] = fmt.Sprintf("h%d", index+1)
	}
	source := fmt.Sprintf("return function(%s) return %s ~= nil end", strings.Join(params, ", "), params[0])
	chunk, err := luascript.Compile(fmt.Sprintf("fixed_%d.lua", count), []byte(source), luascript.CompileOptions{})
	require.NoError(tb, err)
	return chunk
}

func TestVMNewHandleAllocationsFlatInCount(t *testing.T) {
	entityType, err := luascript.NewHandleType("Entity", luascript.HandleTypeOptions{})
	require.NoError(t, err)

	measure := func(handleCount int) float64 {
		chunk := buildFixedArgHandleChunk(t, handleCount)
		vm, vmErr := luascript.NewVM(luascript.VMOptions{})
		require.NoError(t, vmErr)

		entities := make([]*testEntity, handleCount)
		for index := range entities {
			entities[index] = &testEntity{hp: int64(index + 1)}
		}
		args := make([]luascript.Value, handleCount)

		// Warm up pools.
		for index, entity := range entities {
			args[index] = vm.NewHandle(entityType, entity)
		}
		res, callErr := vm.Call(chunk, luascript.CallOptions{}, args...)
		require.NoError(t, callErr)
		require.Equal(t, luascript.Bool(true), res.First())

		return testing.AllocsPerRun(50, func() {
			for index, entity := range entities {
				args[index] = vm.NewHandle(entityType, entity)
			}
			if _, callErr = vm.Call(chunk, luascript.CallOptions{}, args...); callErr != nil {
				t.Fatal(callErr)
			}
		})
	}

	allocs1 := measure(1)
	allocs4 := measure(4)
	allocs8 := measure(8)
	t.Logf("allocs/run: N=1=%.1f N=4=%.1f N=8=%.1f", allocs1, allocs4, allocs8)
	assert.InDelta(t, allocs1, allocs4, 0, "pooled handle allocations must stay flat between N=1 and N=4")
	assert.InDelta(t, allocs1, allocs8, 0, "pooled handle allocations must stay flat between N=1 and N=8")
}

func BenchmarkHandlePerCall(b *testing.B) {
	entityType, err := luascript.NewHandleType("Entity", luascript.HandleTypeOptions{})
	require.NoError(b, err)

	for _, handleCount := range []int{1, 2, 4, 8} {
		chunk := buildFixedArgHandleChunk(b, handleCount)
		entities := make([]*testEntity, handleCount)
		for index := range entities {
			entities[index] = &testEntity{hp: int64(index + 1)}
		}
		args := make([]luascript.Value, handleCount)

		b.Run(fmt.Sprintf("VMNewHandle/N=%d", handleCount), func(b *testing.B) {
			vm, vmErr := luascript.NewVM(luascript.VMOptions{})
			require.NoError(b, vmErr)

			for index, entity := range entities {
				args[index] = vm.NewHandle(entityType, entity)
			}
			res, callErr := vm.Call(chunk, luascript.CallOptions{}, args...)
			require.NoError(b, callErr)
			require.Equal(b, luascript.Bool(true), res.First())

			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				for index, entity := range entities {
					args[index] = vm.NewHandle(entityType, entity)
				}
				if _, callErr = vm.Call(chunk, luascript.CallOptions{}, args...); callErr != nil {
					b.Fatal(callErr)
				}
			}
		})

		b.Run(fmt.Sprintf("HandleTypeNew/N=%d", handleCount), func(b *testing.B) {
			vm, vmErr := luascript.NewVM(luascript.VMOptions{})
			require.NoError(b, vmErr)

			for index, entity := range entities {
				args[index] = entityType.New(entity)
			}
			res, callErr := vm.Call(chunk, luascript.CallOptions{}, args...)
			require.NoError(b, callErr)
			require.Equal(b, luascript.Bool(true), res.First())

			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				for index, entity := range entities {
					args[index] = entityType.New(entity)
				}
				if _, callErr = vm.Call(chunk, luascript.CallOptions{}, args...); callErr != nil {
					b.Fatal(callErr)
				}
			}
		})
	}
}

type testNestedRecord struct {
	name     string
	mayor    *testMob
	citizens []*testMob
	pairKeys []*testMob
}

func TestHostCallNewHandleCallbacksAndIdentity(t *testing.T) {
	mobType := newTestMobType(t)

	townType, err := luascript.NewHandleType("Town", luascript.HandleTypeOptions{
		Index: func(call *luascript.HostCall, field string) (luascript.Value, error) {
			town := call.Receiver().(*testNestedRecord)
			switch field {
			case "mayor":
				return call.NewHandle(mobType, town.mayor), nil
			case "nil_type":
				return call.NewHandle(nil, town.mayor), nil
			case "nil_value":
				return call.NewHandle(mobType, nil), nil
			default:
				return luascript.Nil(), nil
			}
		},
		IndexInt: func(call *luascript.HostCall, index int64) (luascript.Value, error) {
			town := call.Receiver().(*testNestedRecord)
			if index < 1 || int(index) > len(town.citizens) {
				return luascript.Nil(), nil
			}
			return call.NewHandle(mobType, town.citizens[index-1]), nil
		},
		Len: func(call *luascript.HostCall) (int64, error) {
			town := call.Receiver().(*testNestedRecord)
			return int64(len(town.citizens)), nil
		},
		Iterate: func(call *luascript.HostCall, previousKey luascript.Value) (luascript.Value, luascript.Value, error) {
			town := call.Receiver().(*testNestedRecord)
			nextIndex := 0
			if !previousKey.IsNil() {
				handle, ok := previousKey.AsHandle()
				if !ok {
					return luascript.Nil(), luascript.Nil(), fmt.Errorf("expected handle key")
				}
				previousMob, _ := handle.Value.(*testMob)
				found := false
				for index, candidate := range town.pairKeys {
					if candidate == previousMob {
						nextIndex = index + 1
						found = true
						break
					}
				}
				if !found {
					return luascript.Nil(), luascript.Nil(), nil
				}
			}
			if nextIndex >= len(town.pairKeys) {
				return luascript.Nil(), luascript.Nil(), nil
			}
			keyMob := town.pairKeys[nextIndex]
			valueMob := town.citizens[nextIndex]
			return call.NewHandle(mobType, keyMob), call.NewHandle(mobType, valueMob), nil
		},
		Methods: map[string]luascript.HostFunc{
			"find_citizen": func(call *luascript.HostCall) ([]luascript.Value, error) {
				town := call.Receiver().(*testNestedRecord)
				index, argErr := call.ArgInt(1)
				if argErr != nil {
					return nil, argErr
				}
				if index < 1 || int(index) > len(town.citizens) {
					return []luascript.Value{luascript.Nil()}, nil
				}
				return []luascript.Value{call.NewHandle(mobType, town.citizens[index-1])}, nil
			},
		},
	})
	require.NoError(t, err)

	mayor := &testMob{id: "mayor", hp: 100}
	citizenOne := &testMob{id: "citizen-1", hp: 50}
	citizenTwo := &testMob{id: "citizen-2", hp: 60}
	keyOne := &testMob{id: "key-1", hp: 1}
	keyTwo := &testMob{id: "key-2", hp: 2}
	town := &testNestedRecord{
		name:     "Oakvale",
		mayor:    mayor,
		citizens: []*testMob{citizenOne, citizenTwo},
		pairKeys: []*testMob{keyOne, keyTwo},
	}

	makeHandle := luascript.Func("make_handle", func(call *luascript.HostCall) ([]luascript.Value, error) {
		return []luascript.Value{call.NewHandle(mobType, mayor)}, nil
	})

	chunk, err := luascript.Compile("hostcall_newhandle.lua", []byte(`
		return function(town, mayorFromVM, mayorUnpooled, makeHandle)
			local mayorFromIndex = town.mayor
			local mayorFromFunc = makeHandle()
			local firstFromIndexInt = town[1]
			local firstFromMethod = town:find_citizen(1)
			local secondFromIndexInt = town[2]

			local lookup = {}
			lookup[mayorFromIndex] = "matched"

			local pairSummary = ""
			for keyHandle, valueHandle in pairs(town) do
				pairSummary = pairSummary .. keyHandle:id() .. "=" .. valueHandle:id() .. ";"
			end

			return
				mayorFromIndex:id(),
				mayorFromIndex == mayorFromVM,
				rawequal(mayorFromIndex, mayorFromVM),
				mayorFromIndex == mayorUnpooled,
				mayorFromIndex == mayorFromFunc,
				lookup[mayorFromFunc],
				firstFromIndexInt == firstFromMethod,
				firstFromIndexInt:id(),
				secondFromIndexInt:id(),
				pairSummary,
				town.nil_type == nil,
				town.nil_value ~= nil
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	for range 3 {
		result, callErr := instance.Call(
			chunk,
			luascript.CallOptions{},
			instance.NewHandle(townType, town),
			instance.NewHandle(mobType, mayor),
			mobType.New(mayor),
			makeHandle,
		)
		require.NoError(t, callErr)
		require.Len(t, result.Values, 12)
		assert.Equal(t, luascript.String("mayor"), result.Values[0])
		assert.Equal(t, luascript.Bool(true), result.Values[1])
		assert.Equal(t, luascript.Bool(true), result.Values[2])
		assert.Equal(t, luascript.Bool(true), result.Values[3])
		assert.Equal(t, luascript.Bool(true), result.Values[4])
		assert.Equal(t, luascript.String("matched"), result.Values[5])
		assert.Equal(t, luascript.Bool(true), result.Values[6])
		assert.Equal(t, luascript.String("citizen-1"), result.Values[7])
		assert.Equal(t, luascript.String("citizen-2"), result.Values[8])
		assert.Equal(t, luascript.String("key-1=citizen-1;key-2=citizen-2;"), result.Values[9])
		assert.Equal(t, luascript.Bool(true), result.Values[10])
		assert.Equal(t, luascript.Bool(true), result.Values[11])
	}
}

func TestHostCallNewHandleNilValueAndEdgeCases(t *testing.T) {
	mobType := newTestMobType(t)

	var nilCall *luascript.HostCall
	assert.True(t, nilCall.NewHandle(mobType, &testMob{id: "a"}).IsNil())

	zeroCall := luascript.HostCall{}
	assert.True(t, zeroCall.NewHandle(mobType, &testMob{id: "a"}).IsNil())

	var retainedCall *luascript.HostCall
	var nilValueHandle luascript.Value
	inspectFunc := luascript.Func("inspect", func(call *luascript.HostCall) ([]luascript.Value, error) {
		retainedCall = call
		if !call.NewHandle(nil, &testMob{id: "a"}).IsNil() {
			return nil, fmt.Errorf("expected Nil for nil handleType")
		}
		nilValueHandle = call.NewHandle(mobType, nil)
		handleValue, valid := nilValueHandle.AsHandle()
		if !valid || handleValue.Type != "Mob" || handleValue.Value != nil {
			return nil, fmt.Errorf("unexpected nil-value handle: valid=%v type=%q value=%v", valid, handleValue.Type, handleValue.Value)
		}
		return []luascript.Value{nilValueHandle}, nil
	})

	chunk, err := luascript.Compile("nil_value_handle.lua", []byte(`
		return function(inspect)
			return inspect()
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	result, err := instance.Call(chunk, luascript.CallOptions{}, inspectFunc)
	require.NoError(t, err)

	// Returned handle in EvalResult is detached and valid with nil underlying value.
	returnedHandle, valid := result.First().AsHandle()
	require.True(t, valid)
	assert.Equal(t, "Mob", returnedHandle.Type)
	assert.Nil(t, returnedHandle.Value)

	// Retained pooled handle is stale after the call completes.
	_, stillValid := nilValueHandle.AsHandle()
	assert.False(t, stillValid)

	// Retained HostCall returns Nil() after callback return.
	require.NotNil(t, retainedCall)
	assert.True(t, retainedCall.NewHandle(mobType, &testMob{id: "late"}).IsNil())
}

func TestHostCallNewHandleCopiedExpiredCallReturnsNil(t *testing.T) {
	mobType := newTestMobType(t)
	var copiedCall luascript.HostCall

	firstFunc := luascript.Func("first", func(call *luascript.HostCall) ([]luascript.Value, error) {
		copiedCall = *call
		return []luascript.Value{call.NewHandle(mobType, &testMob{id: "first"})}, nil
	})
	secondFunc := luascript.Func("second", func(call *luascript.HostCall) ([]luascript.Value, error) {
		// Using the value copy from firstFunc while secondFunc is active in the same VM.Call must fail closed.
		staleHandle := copiedCall.NewHandle(mobType, &testMob{id: "stale"})
		if !staleHandle.IsNil() {
			return nil, fmt.Errorf("expected Nil from expired copied HostCall, got %v", staleHandle)
		}
		return []luascript.Value{call.NewHandle(mobType, &testMob{id: "second"})}, nil
	})

	chunk, err := luascript.Compile("copied_hostcall.lua", []byte(`
		return function(first, second)
			local a = first()
			local b = second()
			return a:id(), b:id()
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	result, err := instance.Call(chunk, luascript.CallOptions{}, firstFunc, secondFunc)
	require.NoError(t, err)
	require.Len(t, result.Values, 2)
	assert.Equal(t, luascript.String("first"), result.Values[0])
	assert.Equal(t, luascript.String("second"), result.Values[1])

	// After the VM.Call completes, the copied HostCall still returns Nil().
	assert.True(t, copiedCall.NewHandle(mobType, &testMob{id: "after"}).IsNil())
}

func TestHostCallNewHandleStaleAndLifecycle(t *testing.T) {
	mobType := newTestMobType(t)
	mobAlpha := &testMob{id: "alpha", hp: 10}
	mobBeta := &testMob{id: "beta", hp: 20}

	var retainedHandle luascript.Value
	holderType, err := luascript.NewHandleType("Holder", luascript.HandleTypeOptions{
		Index: func(call *luascript.HostCall, field string) (luascript.Value, error) {
			if field == "mob" {
				retainedHandle = call.NewHandle(mobType, call.Receiver().(*testMob))
				return retainedHandle, nil
			}
			return luascript.Nil(), nil
		},
	})
	require.NoError(t, err)

	idChunk, err := luascript.Compile("id_from_handle.lua", []byte(`
		return function(mob)
			return mob:id()
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	readHolderChunk, err := luascript.Compile("read_holder.lua", []byte(`
		return function(holder)
			return holder.mob
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	t.Run("retained handle from Index fails with ErrStaleHandle after call", func(t *testing.T) {
		result, callErr := instance.Call(readHolderChunk, luascript.CallOptions{}, instance.NewHandle(holderType, mobAlpha))
		require.NoError(t, callErr)

		// Detached return value in EvalResult remains valid.
		returnedHandle, returnedValid := result.First().AsHandle()
		require.True(t, returnedValid)
		assert.Equal(t, "Mob", returnedHandle.Type)
		assert.Same(t, mobAlpha, returnedHandle.Value)

		// Retained pooled handle is invalidated after call completion.
		_, ok := retainedHandle.AsHandle()
		assert.False(t, ok)

		_, callErr = instance.Call(idChunk, luascript.CallOptions{}, retainedHandle)
		require.ErrorIs(t, callErr, luascript.ErrStaleHandle)

		// Even after the pool slot is reused, the stale Value still fails loudly.
		fresh := instance.NewHandle(mobType, mobBeta)
		assert.NotEqual(t, retainedHandle, fresh)
		_, callErr = instance.Call(idChunk, luascript.CallOptions{}, retainedHandle)
		require.ErrorIs(t, callErr, luascript.ErrStaleHandle)

		// Using on a different VM also fails loudly.
		otherVM, vmErr := luascript.NewVM(luascript.VMOptions{})
		require.NoError(t, vmErr)
		_, callErr = otherVM.Call(idChunk, luascript.CallOptions{}, retainedHandle)
		require.ErrorIs(t, callErr, luascript.ErrStaleHandle)
	})

	t.Run("resumable call keeps HostCall.NewHandle valid across Resume slices", func(t *testing.T) {
		resumableVM, vmErr := luascript.NewVM(luascript.VMOptions{
			Limits: luascript.Limits{
				MaxSourceBytes:    4096,
				MaxExecutionUnits: 50,
				MaxMemoryBytes:    1 << 20,
			},
		})
		require.NoError(t, vmErr)

		loopChunk, compileErr := luascript.Compile("resume_hostcall_handle.lua", []byte(`
			return function(holder)
				local mob = holder.mob
				local sum = 0
				for i = 1, 20 do
					sum = sum + i
				end
				return mob:id(), sum
			end
		`), luascript.CompileOptions{})
		require.NoError(t, compileErr)

		_, suspended, callErr := resumableVM.StartCall(loopChunk, luascript.CallOptions{}, resumableVM.NewHandle(holderType, mobAlpha))
		require.NoError(t, callErr)
		require.NotNil(t, suspended)

		var finalResult luascript.EvalResult
		for {
			var done bool
			finalResult, done, callErr = suspended.Resume(luascript.ResumeOptions{ExecutionUnits: 50})
			require.NoError(t, callErr)
			if done {
				break
			}
		}
		assert.Equal(t, luascript.String("alpha"), finalResult.Values[0])
		assert.Equal(t, luascript.Int(210), finalResult.Values[1])

		_, ok := retainedHandle.AsHandle()
		assert.False(t, ok)
		_, callErr = resumableVM.Call(idChunk, luascript.CallOptions{}, retainedHandle)
		require.ErrorIs(t, callErr, luascript.ErrStaleHandle)
	})

	t.Run("does not pin nested receiver after call", func(t *testing.T) {
		nestedChunk, compileErr := luascript.Compile("nested_id.lua", []byte(`
			return function(holder)
				return holder.mob:id()
			end
		`), luascript.CompileOptions{})
		require.NoError(t, compileErr)

		gcVM, vmErr := luascript.NewVM(luascript.VMOptions{})
		require.NoError(t, vmErr)

		var weakRef weak.Pointer[testMob]
		func() {
			ephemeral := &testMob{id: "ephemeral-nested", hp: 1}
			weakRef = weak.Make(ephemeral)
			result, callErr := gcVM.Call(nestedChunk, luascript.CallOptions{}, gcVM.NewHandle(holderType, ephemeral))
			require.NoError(t, callErr)
			assert.Equal(t, luascript.String("ephemeral-nested"), result.First())
		}()
		retainedHandle = luascript.Nil()

		for range 10 {
			runtime.GC()
			if weakRef.Value() == nil {
				break
			}
		}
		assert.Nil(t, weakRef.Value(), "released handle pool slot must not pin nested receiver past the call")
		runtime.KeepAlive(gcVM)
	})
}

func TestHostCallNewHandleUsageAndObjectIDIdentical(t *testing.T) {
	mobType := newTestMobType(t)
	makeContainerType := func(pooled bool) *luascript.HandleType {
		containerType, err := luascript.NewHandleType("Container", luascript.HandleTypeOptions{
			Index: func(call *luascript.HostCall, field string) (luascript.Value, error) {
				town := call.Receiver().(*testNestedRecord)
				if field == "mayor" {
					if pooled {
						return call.NewHandle(mobType, town.mayor), nil
					}
					return mobType.New(town.mayor), nil
				}
				return luascript.Nil(), nil
			},
			IndexInt: func(call *luascript.HostCall, index int64) (luascript.Value, error) {
				town := call.Receiver().(*testNestedRecord)
				if index < 1 || int(index) > len(town.citizens) {
					return luascript.Nil(), nil
				}
				if pooled {
					return call.NewHandle(mobType, town.citizens[index-1]), nil
				}
				return mobType.New(town.citizens[index-1]), nil
			},
		})
		require.NoError(t, err)
		return containerType
	}

	pooledContainerType := makeContainerType(true)
	unpooledContainerType := makeContainerType(false)

	chunk, err := luascript.Compile("nested_usage.lua", []byte(`
		return function(town)
			local mayor = town.mayor
			local first = town[1]
			local second = town[2]
			return mayor:id() .. "|" .. first:id() .. "|" .. second:id() .. "|" .. tostring(mayor) .. "|" .. tostring(first) .. "|" .. tostring(second)
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	town := &testNestedRecord{
		mayor: &testMob{id: "mayor", hp: 100},
		citizens: []*testMob{
			{id: "one", hp: 10},
			{id: "two", hp: 20},
		},
	}

	pooledVM, err := luascript.NewStrictVM(luascript.VMOptions{})
	require.NoError(t, err)
	unpooledVM, err := luascript.NewStrictVM(luascript.VMOptions{})
	require.NoError(t, err)

	firstPooled, err := pooledVM.Call(chunk, luascript.CallOptions{}, pooledVM.NewHandle(pooledContainerType, town))
	require.NoError(t, err)
	secondPooled, err := pooledVM.Call(chunk, luascript.CallOptions{}, pooledVM.NewHandle(pooledContainerType, town))
	require.NoError(t, err)

	require.NoError(t, pooledVM.Reset(luascript.Limits{}))
	afterReset, err := pooledVM.Call(chunk, luascript.CallOptions{}, pooledVM.NewHandle(pooledContainerType, town))
	require.NoError(t, err)

	firstUnpooled, err := unpooledVM.Call(chunk, luascript.CallOptions{}, unpooledContainerType.New(town))
	require.NoError(t, err)
	secondUnpooled, err := unpooledVM.Call(chunk, luascript.CallOptions{}, unpooledContainerType.New(town))
	require.NoError(t, err)

	assert.Equal(t, firstUnpooled.Usage, firstPooled.Usage)
	assert.Equal(t, secondUnpooled.Usage, secondPooled.Usage)
	assert.Equal(t, secondPooled.Usage, afterReset.Usage)
	assert.Equal(t, firstUnpooled.Values, firstPooled.Values)
	assert.Equal(t, firstPooled.Values, secondPooled.Values)
	assert.Equal(t, firstPooled.Values, afterReset.Values)
}

func makeNestedProjectionTypes(tb testing.TB, pooled bool) (*luascript.HandleType, *luascript.HandleType) {
	tb.Helper()
	itemType, err := luascript.NewHandleType("ProjectedItem", luascript.HandleTypeOptions{
		Index: func(call *luascript.HostCall, field string) (luascript.Value, error) {
			if field == "hp" {
				return luascript.Int(call.Receiver().(*testEntity).hp), nil
			}
			return luascript.Nil(), nil
		},
	})
	require.NoError(tb, err)

	listType, err := luascript.NewHandleType("ProjectedList", luascript.HandleTypeOptions{
		Index: func(call *luascript.HostCall, field string) (luascript.Value, error) {
			items := call.Receiver().([]*testEntity)
			if field == "leader" && len(items) > 0 {
				if pooled {
					return call.NewHandle(itemType, items[0]), nil
				}
				return itemType.New(items[0]), nil
			}
			return luascript.Nil(), nil
		},
		IndexInt: func(call *luascript.HostCall, index int64) (luascript.Value, error) {
			items := call.Receiver().([]*testEntity)
			if index < 1 || int(index) > len(items) {
				return luascript.Nil(), nil
			}
			if pooled {
				return call.NewHandle(itemType, items[index-1]), nil
			}
			return itemType.New(items[index-1]), nil
		},
		Len: func(call *luascript.HostCall) (int64, error) {
			return int64(len(call.Receiver().([]*testEntity))), nil
		},
	})
	require.NoError(tb, err)
	return listType, itemType
}

func TestHostCallNewHandleAllocationsFlatInCount(t *testing.T) {
	listType, _ := makeNestedProjectionTypes(t, true)
	chunk, err := luascript.Compile("nested_projection.lua", []byte(`
		return function(list)
			local total = list.leader.hp
			for i = 1, #list do
				total = total + list[i].hp
			end
			return total
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	measure := func(itemCount int) float64 {
		instance, vmErr := luascript.NewVM(luascript.VMOptions{})
		require.NoError(t, vmErr)

		items := make([]*testEntity, itemCount)
		for index := range items {
			items[index] = &testEntity{hp: int64(index + 1)}
		}

		// Warm up pools.
		result, callErr := instance.Call(chunk, luascript.CallOptions{}, instance.NewHandle(listType, items))
		require.NoError(t, callErr)
		expected := int64(1 + itemCount*(itemCount+1)/2)
		require.Equal(t, luascript.Int(expected), result.First())

		return testing.AllocsPerRun(50, func() {
			if _, callErr = instance.Call(chunk, luascript.CallOptions{}, instance.NewHandle(listType, items)); callErr != nil {
				t.Fatal(callErr)
			}
		})
	}

	allocs1 := measure(1)
	allocs8 := measure(8)
	allocs16 := measure(16)
	t.Logf("nested projection allocs/run: N=1=%.1f N=8=%.1f N=16=%.1f", allocs1, allocs8, allocs16)
	assert.InDelta(t, allocs1, allocs8, 0, "pooled nested handle allocations must stay flat between N=1 and N=8")
	assert.InDelta(t, allocs1, allocs16, 0, "pooled nested handle allocations must stay flat between N=1 and N=16")
}

func BenchmarkHostCallNewHandle(b *testing.B) {
	chunk, err := luascript.Compile("bench_nested_projection.lua", []byte(`
		return function(list)
			local total = list.leader.hp
			for i = 1, #list do
				total = total + list[i].hp
			end
			return total
		end
	`), luascript.CompileOptions{})
	require.NoError(b, err)

	pooledListType, _ := makeNestedProjectionTypes(b, true)
	unpooledListType, _ := makeNestedProjectionTypes(b, false)

	for _, itemCount := range []int{1, 4, 8, 16} {
		items := make([]*testEntity, itemCount)
		for index := range items {
			items[index] = &testEntity{hp: int64(index + 1)}
		}
		expected := luascript.Int(int64(1 + itemCount*(itemCount+1)/2))

		b.Run(fmt.Sprintf("HostCallNewHandle/N=%d", itemCount), func(b *testing.B) {
			instance, vmErr := luascript.NewVM(luascript.VMOptions{})
			require.NoError(b, vmErr)

			result, callErr := instance.Call(chunk, luascript.CallOptions{}, instance.NewHandle(pooledListType, items))
			require.NoError(b, callErr)
			require.Equal(b, expected, result.First())

			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				if _, callErr = instance.Call(chunk, luascript.CallOptions{}, instance.NewHandle(pooledListType, items)); callErr != nil {
					b.Fatal(callErr)
				}
			}
		})

		b.Run(fmt.Sprintf("HandleTypeNew/N=%d", itemCount), func(b *testing.B) {
			instance, vmErr := luascript.NewVM(luascript.VMOptions{})
			require.NoError(b, vmErr)

			result, callErr := instance.Call(chunk, luascript.CallOptions{}, instance.NewHandle(unpooledListType, items))
			require.NoError(b, callErr)
			require.Equal(b, expected, result.First())

			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				if _, callErr = instance.Call(chunk, luascript.CallOptions{}, instance.NewHandle(unpooledListType, items)); callErr != nil {
					b.Fatal(callErr)
				}
			}
		})
	}
}
