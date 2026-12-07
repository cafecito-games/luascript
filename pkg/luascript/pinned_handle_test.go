package luascript_test

import (
	"runtime"
	"testing"
	"weak"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

type pinnedTestCtx struct {
	name  string
	tick  int64
	items []int64
}

func newPinnedTestCtxType(t testing.TB) *luascript.HandleType {
	t.Helper()
	handleType, err := luascript.NewHandleType("PinnedCtx", luascript.HandleTypeOptions{
		Methods: map[string]luascript.HostFunc{
			"name": func(call *luascript.HostCall) ([]luascript.Value, error) {
				ctx, ok := call.Receiver().(*pinnedTestCtx)
				if !ok || ctx == nil {
					return []luascript.Value{luascript.String("<nil>")}, nil
				}
				return []luascript.Value{luascript.String(ctx.name)}, nil
			},
			"tick_via_arg": func(call *luascript.HostCall) ([]luascript.Value, error) {
				raw, argErr := call.ArgHandle(0, "PinnedCtx")
				if argErr != nil {
					return nil, argErr
				}
				ctx, ok := raw.(*pinnedTestCtx)
				if !ok || ctx == nil {
					return []luascript.Value{luascript.Int(-1)}, nil
				}
				return []luascript.Value{luascript.Int(ctx.tick)}, nil
			},
		},
		Index: func(call *luascript.HostCall, field string) (luascript.Value, error) {
			ctx, ok := call.Receiver().(*pinnedTestCtx)
			if !ok || ctx == nil {
				return luascript.Nil(), nil
			}
			switch field {
			case "tick":
				return luascript.Int(ctx.tick), nil
			case "name_field":
				return luascript.String(ctx.name), nil
			default:
				return luascript.Nil(), nil
			}
		},
		IndexInt: func(call *luascript.HostCall, index int64) (luascript.Value, error) {
			ctx, ok := call.Receiver().(*pinnedTestCtx)
			if !ok || ctx == nil || index < 1 || int(index) > len(ctx.items) {
				return luascript.Nil(), nil
			}
			return luascript.Int(ctx.items[index-1]), nil
		},
		Len: func(call *luascript.HostCall) (int64, error) {
			ctx, ok := call.Receiver().(*pinnedTestCtx)
			if !ok || ctx == nil {
				return 0, nil
			}
			return int64(len(ctx.items)), nil
		},
		Iterate: func(call *luascript.HostCall, previousKey luascript.Value) (luascript.Value, luascript.Value, error) {
			ctx, ok := call.Receiver().(*pinnedTestCtx)
			if !ok || ctx == nil || len(ctx.items) == 0 {
				return luascript.Nil(), luascript.Nil(), nil
			}
			var nextIndex int64 = 1
			if !previousKey.IsNil() {
				prev, ok := previousKey.AsInt()
				if !ok {
					return luascript.Nil(), luascript.Nil(), nil
				}
				nextIndex = prev + 1
			}
			if int(nextIndex) > len(ctx.items) {
				return luascript.Nil(), luascript.Nil(), nil
			}
			return luascript.Int(nextIndex), luascript.Int(ctx.items[nextIndex-1]), nil
		},
	})
	require.NoError(t, err)
	return handleType
}

func TestPinnedHandleRebindAcrossCallsAndUsageParity(t *testing.T) {
	ctxType := newPinnedTestCtxType(t)

	chunk, err := luascript.Compile("pinned_handle_rebind.lua", []byte(`
		return function(ctx)
			local sum = 0
			for k, v in pairs(ctx) do
				sum = sum + k * v
			end
			return ctx:name(), ctx:tick_via_arg(), ctx.tick, ctx[1], #ctx, sum
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	toStringChunk, err := luascript.Compile("pinned_handle_tostring.lua", []byte(`
		return function(ctx)
			return tostring(ctx)
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	pinnedVM, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)
	pooledVM, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	pinned, err := pinnedVM.NewPinnedHandle(ctxType)
	require.NoError(t, err)
	require.True(t, pinned.Active())
	assert.Same(t, ctxType, pinned.Type())

	// Cache Value() once outside the loop and reuse across Rebind calls.
	cachedVal := pinned.Value()
	assert.Equal(t, luascript.KindHandle, cachedVal.Kind())

	contexts := []*pinnedTestCtx{
		{name: "alpha", tick: 10, items: []int64{2, 4}},
		{name: "beta", tick: 20, items: []int64{3, 5}},
		{name: "gamma", tick: 30, items: []int64{7, 11}},
	}

	var firstToString luascript.Value
	for index, ctx := range contexts {
		require.NoError(t, pinned.Rebind(ctx))

		handleVal, ok := cachedVal.AsHandle()
		require.True(t, ok)
		assert.Equal(t, "PinnedCtx", handleVal.Type)
		assert.Same(t, ctx, handleVal.Value)

		pinnedRes, callErr := pinnedVM.Call(chunk, luascript.CallOptions{}, cachedVal)
		require.NoError(t, callErr)
		pooledRes, callErr := pooledVM.Call(chunk, luascript.CallOptions{}, pooledVM.NewHandle(ctxType, ctx))
		require.NoError(t, callErr)

		require.Len(t, pinnedRes.Values, 6)
		assert.Equal(t, luascript.String(ctx.name), pinnedRes.Values[0])
		assert.Equal(t, luascript.Int(ctx.tick), pinnedRes.Values[1])
		assert.Equal(t, luascript.Int(ctx.tick), pinnedRes.Values[2])
		assert.Equal(t, luascript.Int(ctx.items[0]), pinnedRes.Values[3])
		assert.Equal(t, luascript.Int(int64(len(ctx.items))), pinnedRes.Values[4])
		assert.Equal(t, luascript.Int(ctx.items[0]+2*ctx.items[1]), pinnedRes.Values[5])
		assert.Equal(t, pooledRes.Values, pinnedRes.Values)

		// Exact quota parity with VM.NewHandle on every call (including first call).
		assert.Equal(t, pooledRes.Usage, pinnedRes.Usage, "call %d usage must match NewHandle", index)

		// Deterministic tostring across calls on the same PinnedHandle.
		tsRes, callErr := pinnedVM.Call(toStringChunk, luascript.CallOptions{}, cachedVal)
		require.NoError(t, callErr)
		if index == 0 {
			firstToString = tsRes.First()
		} else {
			assert.Equal(t, firstToString, tsRes.First())
		}
	}
}

func TestPinnedHandleIdentityAndMultiRefCharging(t *testing.T) {
	ctxType := newPinnedTestCtxType(t)

	chunk, err := luascript.Compile("pinned_identity.lua", []byte(`
		return function(a1, a2, b)
			local tbl = {}
			tbl[a1] = "slot-a"
			tbl[b] = "slot-b"
			return a1 == a2, rawequal(a1, a2), a1 == b, tbl[a2], tbl[b], a1:name(), b:name()
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	slotA, err := instance.NewPinnedHandle(ctxType)
	require.NoError(t, err)
	slotB, err := instance.NewPinnedHandle(ctxType)
	require.NoError(t, err)

	shared := &pinnedTestCtx{name: "shared", tick: 1}
	require.NoError(t, slotA.Rebind(shared))
	require.NoError(t, slotB.Rebind(shared))

	res, err := instance.Call(chunk, luascript.CallOptions{}, slotA.Value(), slotA.Value(), slotB.Value())
	require.NoError(t, err)
	require.Len(t, res.Values, 7)
	assert.Equal(t, luascript.Bool(true), res.Values[0])
	assert.Equal(t, luascript.Bool(true), res.Values[1])
	assert.Equal(t, luascript.Bool(false), res.Values[2], "distinct pinned slots have distinct Lua identity")
	assert.Equal(t, luascript.String("slot-a"), res.Values[3])
	assert.Equal(t, luascript.String("slot-b"), res.Values[4])
	assert.Equal(t, luascript.String("shared"), res.Values[5])
	assert.Equal(t, luascript.String("shared"), res.Values[6])

	// Verify passing the same PinnedHandle twice charges once per call (matching NewHandle).
	multiChunk, err := luascript.Compile("multi_pinned.lua", []byte(`
		return function(a, b)
			return a == b
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	pinnedVM, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)
	pooledVM, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	slot, err := pinnedVM.NewPinnedHandle(ctxType)
	require.NoError(t, err)
	require.NoError(t, slot.Rebind(shared))

	pinnedRes, err := pinnedVM.Call(multiChunk, luascript.CallOptions{}, slot.Value(), slot.Value())
	require.NoError(t, err)
	pooledRes, err := pooledVM.Call(multiChunk, luascript.CallOptions{}, pooledVM.NewHandle(ctxType, shared), pooledVM.NewHandle(ctxType, shared))
	require.NoError(t, err)
	assert.Equal(t, luascript.Bool(true), pinnedRes.First())
	assert.Equal(t, pooledRes.Usage, pinnedRes.Usage)
}

func TestPinnedHandleTypeSafetyAndDescriptorMismatch(t *testing.T) {
	ctxType := newPinnedTestCtxType(t)
	otherType, err := luascript.NewHandleType("OtherType", luascript.HandleTypeOptions{
		Methods: map[string]luascript.HostFunc{
			"other": func(call *luascript.HostCall) ([]luascript.Value, error) {
				raw, argErr := call.ArgHandle(0, "OtherType")
				if argErr != nil {
					return nil, argErr
				}
				return []luascript.Value{luascript.Bool(raw != nil)}, nil
			},
		},
	})
	require.NoError(t, err)

	inspectWrongType := luascript.Func("expect_other", func(call *luascript.HostCall) ([]luascript.Value, error) {
		_, argErr := call.ArgHandle(0, "OtherType")
		if argErr != nil {
			return nil, argErr
		}
		return []luascript.Value{luascript.Bool(true)}, nil
	})

	chunk, err := luascript.Compile("type_mismatch.lua", []byte(`
		return function(ctx, other, check)
			local okArg, errArg = pcall(check, ctx)
			local okMethod, errMethod = pcall(other.other, ctx)
			return okArg, tostring(errArg), okMethod, tostring(errMethod)
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	pinnedCtx, err := instance.NewPinnedHandle(ctxType)
	require.NoError(t, err)
	require.NoError(t, pinnedCtx.Rebind(&pinnedTestCtx{name: "ctx"}))

	pinnedOther, err := instance.NewPinnedHandle(otherType)
	require.NoError(t, err)
	require.NoError(t, pinnedOther.Rebind("other"))

	res, err := instance.Call(chunk, luascript.CallOptions{}, pinnedCtx.Value(), pinnedOther.Value(), inspectWrongType)
	require.NoError(t, err)
	require.Len(t, res.Values, 4)
	assert.Equal(t, luascript.Bool(false), res.Values[0])
	errMsg, ok := res.Values[1].AsString()
	require.True(t, ok)
	assert.Contains(t, errMsg, "expected OtherType handle, got PinnedCtx handle")
	assert.Equal(t, luascript.Bool(false), res.Values[2])
	methodErrMsg, ok := res.Values[3].AsString()
	require.True(t, ok)
	assert.Contains(t, methodErrMsg, "expected OtherType handle, got PinnedCtx handle")
}

func TestPinnedHandleDetachesOnReturnAndError(t *testing.T) {
	ctxType := newPinnedTestCtxType(t)

	returnChunk, err := luascript.Compile("return_pinned.lua", []byte(`
		return function(ctx)
			return ctx
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	errorChunk, err := luascript.Compile("error_pinned.lua", []byte(`
		return function(ctx)
			error(ctx)
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	pinned, err := instance.NewPinnedHandle(ctxType)
	require.NoError(t, err)

	ctx1 := &pinnedTestCtx{name: "first", tick: 1}
	ctx2 := &pinnedTestCtx{name: "second", tick: 2}
	require.NoError(t, pinned.Rebind(ctx1))

	res, err := instance.Call(returnChunk, luascript.CallOptions{}, pinned.Value())
	require.NoError(t, err)
	returned := res.First()

	_, err = instance.Call(errorChunk, luascript.CallOptions{}, pinned.Value())
	var runtimeErr *luascript.RuntimeError
	require.ErrorAs(t, err, &runtimeErr)
	erroredVal := runtimeErr.Value

	// Rebind, Clear, and Release must not mutate previously returned or errored snapshots.
	require.NoError(t, pinned.Rebind(ctx2))
	pinned.Clear()
	pinned.Release()

	retHandle, ok := returned.AsHandle()
	require.True(t, ok)
	assert.Equal(t, "PinnedCtx", retHandle.Type)
	assert.Same(t, ctx1, retHandle.Value)

	errHandle, ok := erroredVal.AsHandle()
	require.True(t, ok)
	assert.Equal(t, "PinnedCtx", errHandle.Type)
	assert.Same(t, ctx1, errHandle.Value)
}

func TestPinnedHandleClearAndGCHygiene(t *testing.T) {
	ctxType := newPinnedTestCtxType(t)

	chunk, err := luascript.Compile("pinned_clear.lua", []byte(`
		return function(ctx)
			return ctx:name(), ctx.tick
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	pinned, err := instance.NewPinnedHandle(ctxType)
	require.NoError(t, err)

	// Initially bound to nil.
	resNil, err := instance.Call(chunk, luascript.CallOptions{}, pinned.Value())
	require.NoError(t, err)
	assert.Equal(t, luascript.String("<nil>"), resNil.Values[0])
	assert.True(t, resNil.Values[1].IsNil())

	// Bind an object, call, then Clear and verify GC can collect the bound object.
	weakRef := func() weak.Pointer[pinnedTestCtx] {
		ephemeral := &pinnedTestCtx{name: "ephemeral", tick: 77}
		require.NoError(t, pinned.Rebind(ephemeral))
		res, callErr := instance.Call(chunk, luascript.CallOptions{}, pinned.Value())
		require.NoError(t, callErr)
		assert.Equal(t, luascript.String("ephemeral"), res.Values[0])
		assert.Equal(t, luascript.Int(77), res.Values[1])
		pinned.Clear()
		return weak.Make(ephemeral)
	}()

	for range 10 {
		runtime.GC()
		if weakRef.Value() == nil {
			break
		}
	}
	assert.Nil(t, weakRef.Value(), "Clear() must drop bound Go reference for GC")

	// Slot remains active and reusable after Clear().
	assert.True(t, pinned.Active())
	resAfterClear, err := instance.Call(chunk, luascript.CallOptions{}, pinned.Value())
	require.NoError(t, err)
	assert.Equal(t, luascript.String("<nil>"), resAfterClear.Values[0])

	require.NoError(t, pinned.Rebind(&pinnedTestCtx{name: "rebound", tick: 88}))
	resRebound, err := instance.Call(chunk, luascript.CallOptions{}, pinned.Value())
	require.NoError(t, err)
	assert.Equal(t, luascript.String("rebound"), resRebound.Values[0])
	assert.Equal(t, luascript.Int(88), resRebound.Values[1])
}

func TestPinnedHandleReleaseInvalidation(t *testing.T) {
	ctxType := newPinnedTestCtxType(t)

	chunk, err := luascript.Compile("pinned_release.lua", []byte(`
		return function(ctx)
			return ctx:name()
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	evalChunk, err := luascript.Compile("pinned_release_eval.lua", []byte(`
		return ctx:name()
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	pinned, err := instance.NewPinnedHandle(ctxType)
	require.NoError(t, err)
	staleVal := pinned.Value()

	weakRef := func() weak.Pointer[pinnedTestCtx] {
		ephemeral := &pinnedTestCtx{name: "release-me", tick: 1}
		require.NoError(t, pinned.Rebind(ephemeral))
		pinned.Release()
		return weak.Make(ephemeral)
	}()

	// Release is idempotent.
	pinned.Release()
	pinned.Clear()

	assert.False(t, pinned.Active())
	assert.Nil(t, pinned.Type())
	assert.True(t, pinned.Value().IsNil())

	_, ok := staleVal.AsHandle()
	assert.False(t, ok)

	require.ErrorIs(t, pinned.Rebind(&pinnedTestCtx{name: "nope"}), luascript.ErrStaleHandle)

	_, err = instance.Call(chunk, luascript.CallOptions{}, staleVal)
	require.ErrorIs(t, err, luascript.ErrStaleHandle)

	_, err = instance.Eval(evalChunk, luascript.CallOptions{Globals: map[string]luascript.Value{"ctx": staleVal}})
	require.ErrorIs(t, err, luascript.ErrStaleHandle)

	_, err = instance.Pin(staleVal)
	require.ErrorIs(t, err, luascript.ErrStaleHandle)

	for range 10 {
		runtime.GC()
		if weakRef.Value() == nil {
			break
		}
	}
	assert.Nil(t, weakRef.Value(), "Release() must drop bound Go reference for GC")
}

func TestPinnedHandleSurvivesResetAndClearsBoundValue(t *testing.T) {
	ctxType := newPinnedTestCtxType(t)

	chunk, err := luascript.Compile("pinned_reset.lua", []byte(`
		return function(ctx)
			return ctx:name(), ctx.tick
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	pinned, err := instance.NewPinnedHandle(ctxType)
	require.NoError(t, err)

	weakRef := func() weak.Pointer[pinnedTestCtx] {
		ephemeral := &pinnedTestCtx{name: "before-reset", tick: 42}
		require.NoError(t, pinned.Rebind(ephemeral))
		res, callErr := instance.Call(chunk, luascript.CallOptions{}, pinned.Value())
		require.NoError(t, callErr)
		assert.Equal(t, luascript.String("before-reset"), res.Values[0])
		require.NoError(t, instance.Reset(luascript.Limits{}))
		return weak.Make(ephemeral)
	}()

	for range 10 {
		runtime.GC()
		if weakRef.Value() == nil {
			break
		}
	}
	assert.Nil(t, weakRef.Value(), "VM.Reset() must clear pinned handle bound Go values for GC")

	// PinnedHandle survives Reset, starts with nil bound value, and can be rebound.
	assert.True(t, pinned.Active())
	resNil, err := instance.Call(chunk, luascript.CallOptions{}, pinned.Value())
	require.NoError(t, err)
	assert.Equal(t, luascript.String("<nil>"), resNil.Values[0])

	require.NoError(t, pinned.Rebind(&pinnedTestCtx{name: "after-reset", tick: 99}))
	resAfter, err := instance.Call(chunk, luascript.CallOptions{}, pinned.Value())
	require.NoError(t, err)
	assert.Equal(t, luascript.String("after-reset"), resAfter.Values[0])
	assert.Equal(t, luascript.Int(99), resAfter.Values[1])

	// Tight memory limit after Reset still enforces synthetic metatable/userdata quota.
	require.NoError(t, instance.Reset(luascript.Limits{
		MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
		MaxExecutionUnits: luascript.DefaultMaxExecutionUnits,
		MaxMemoryBytes:    resAfter.Usage.MemoryBytes - 1,
	}))
	require.NoError(t, pinned.Rebind(&pinnedTestCtx{name: "tight", tick: 1}))
	_, err = instance.Call(chunk, luascript.CallOptions{}, pinned.Value())
	require.ErrorIs(t, err, luascript.ErrMemoryLimitExceeded)
}

func TestPinnedHandleVMIsolationAndPinInteraction(t *testing.T) {
	ctxType := newPinnedTestCtxType(t)

	chunk, err := luascript.Compile("pinned_iso.lua", []byte(`
		return function(ctx)
			return ctx:name()
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	vm1, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)
	vm2, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	pinned, err := vm1.NewPinnedHandle(ctxType)
	require.NoError(t, err)
	require.NoError(t, pinned.Rebind(&pinnedTestCtx{name: "vm1"}))

	// Using vm1's PinnedHandle on vm2 fails with ErrStaleHandle.
	_, err = vm2.Call(chunk, luascript.CallOptions{}, pinned.Value())
	require.ErrorIs(t, err, luascript.ErrStaleHandle)

	_, err = vm2.Pin(pinned.Value())
	require.ErrorIs(t, err, luascript.ErrStaleHandle)

	// Pinning on owning VM is idempotent; nesting inside a FrozenTable is rejected with ErrNotPinnable.
	repinned, err := vm1.Pin(pinned.Value())
	require.NoError(t, err)
	assert.Equal(t, pinned.Value(), repinned)

	_, err = vm1.Pin(luascript.FrozenTable(map[string]luascript.Value{
		"ctx": pinned.Value(),
	}))
	require.ErrorIs(t, err, luascript.ErrNotPinnable)
}

func TestPinnedHandleNilNonComparableAndActiveVMGuards(t *testing.T) {
	ctxType := newPinnedTestCtxType(t)

	// Nil VM / nil HandleType / nil PinnedHandle safety.
	var nilVM *luascript.VM
	_, err := nilVM.NewPinnedHandle(ctxType)
	require.ErrorIs(t, err, luascript.ErrNotPinnable)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)
	_, err = instance.NewPinnedHandle(nil)
	require.ErrorIs(t, err, luascript.ErrNotPinnable)

	var nilHandle *luascript.PinnedHandle
	assert.False(t, nilHandle.Active())
	assert.Nil(t, nilHandle.Type())
	assert.True(t, nilHandle.Value().IsNil())
	require.ErrorIs(t, nilHandle.Rebind("x"), luascript.ErrStaleHandle)
	nilHandle.Clear()
	nilHandle.Release()

	// Non-comparable Go values (slice, map, func) work safely via Rebind.
	boxType, err := luascript.NewHandleType("NonCompBox", luascript.HandleTypeOptions{
		Methods: map[string]luascript.HostFunc{
			"len": func(call *luascript.HostCall) ([]luascript.Value, error) {
				switch v := call.Receiver().(type) {
				case []int:
					return []luascript.Value{luascript.Int(int64(len(v)))}, nil
				case map[string]int:
					return []luascript.Value{luascript.Int(int64(len(v)))}, nil
				case func() int:
					return []luascript.Value{luascript.Int(int64(v()))}, nil
				default:
					return []luascript.Value{luascript.Int(0)}, nil
				}
			},
		},
	})
	require.NoError(t, err)

	boxChunk, err := luascript.Compile("noncomp_pinned.lua", []byte(`
		return function(box)
			return box:len()
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	pinnedBox, err := instance.NewPinnedHandle(boxType)
	require.NoError(t, err)

	require.NoError(t, pinnedBox.Rebind([]int{1, 2, 3}))
	// Value remains comparable as a Go map key even when bound to a slice.
	keySet := map[luascript.Value]bool{pinnedBox.Value(): true}
	assert.True(t, keySet[pinnedBox.Value()])
	res, err := instance.Call(boxChunk, luascript.CallOptions{}, pinnedBox.Value())
	require.NoError(t, err)
	assert.Equal(t, luascript.Int(3), res.First())

	require.NoError(t, pinnedBox.Rebind(map[string]int{"a": 1, "b": 2}))
	res, err = instance.Call(boxChunk, luascript.CallOptions{}, pinnedBox.Value())
	require.NoError(t, err)
	assert.Equal(t, luascript.Int(2), res.First())

	require.NoError(t, pinnedBox.Rebind(func() int { return 42 }))
	res, err = instance.Call(boxChunk, luascript.CallOptions{}, pinnedBox.Value())
	require.NoError(t, err)
	assert.Equal(t, luascript.Int(42), res.First())

	// Running VM guard.
	pinned, err := instance.NewPinnedHandle(ctxType)
	require.NoError(t, err)
	require.NoError(t, pinned.Rebind(&pinnedTestCtx{name: "running"}))

	var newErr, rebindErr error
	guardChunk, err := luascript.Compile("running_guard.lua", []byte(`
		return function(ctx, trigger)
			trigger()
			return ctx:name()
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	trigger := luascript.Func("trigger", func(_ *luascript.HostCall) ([]luascript.Value, error) {
		_, newErr = instance.NewPinnedHandle(ctxType)
		rebindErr = pinned.Rebind(&pinnedTestCtx{name: "mutated"})
		pinned.Clear()
		pinned.Release()
		return nil, nil
	})
	res, err = instance.Call(guardChunk, luascript.CallOptions{}, pinned.Value(), trigger)
	require.NoError(t, err)
	assert.Equal(t, luascript.String("running"), res.First())
	assert.True(t, pinned.Active(), "Release during active call must be a no-op")
	var rtErr *luascript.RuntimeError
	require.ErrorAs(t, newErr, &rtErr)
	assert.Contains(t, rtErr.Message, "reentrant")
	require.ErrorAs(t, rebindErr, &rtErr)
	assert.Contains(t, rtErr.Message, "reentrant")

	// Suspended VM guard + resumable StartCall/Resume support.
	loopChunk, err := luascript.Compile("suspended_pinned.lua", []byte(`
		return function(ctx)
			local sum = 0
			for i = 1, 200 do
				sum = sum + i
			end
			return ctx:name(), sum
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	require.NoError(t, instance.Reset(luascript.Limits{
		MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
		MaxExecutionUnits: 120,
		MaxMemoryBytes:    luascript.DefaultMaxMemoryBytes,
	}))
	require.NoError(t, pinned.Rebind(&pinnedTestCtx{name: "resumable"}))

	_, suspended, err := instance.StartCall(loopChunk, luascript.CallOptions{}, pinned.Value())
	require.NoError(t, err)
	require.NotNil(t, suspended)

	_, err = instance.NewPinnedHandle(ctxType)
	require.ErrorIs(t, err, luascript.ErrVMSuspended)
	require.ErrorIs(t, pinned.Rebind(&pinnedTestCtx{name: "nope"}), luascript.ErrVMSuspended)
	pinned.Clear()
	pinned.Release()
	assert.True(t, pinned.Active())

	var finalRes luascript.EvalResult
	for {
		var done bool
		finalRes, done, err = suspended.Resume(luascript.ResumeOptions{ExecutionUnits: 500})
		require.NoError(t, err)
		if done {
			break
		}
	}
	assert.Equal(t, luascript.String("resumable"), finalRes.Values[0])
	assert.Equal(t, luascript.Int(20100), finalRes.Values[1])

	// Release succeeds after completion.
	pinned.Release()
	assert.False(t, pinned.Active())
}

func BenchmarkHandleBindingFreshNewHandle(b *testing.B) {
	ctxType := newPinnedTestCtxType(b)
	chunk, err := luascript.Compile("bench_fresh_handle.lua", []byte(`
		return function(ctx)
			return ctx ~= nil
		end
	`), luascript.CompileOptions{})
	if err != nil {
		b.Fatal(err)
	}

	instance, err := luascript.NewVM(luascript.VMOptions{UncheckedBytecode: true})
	if err != nil {
		b.Fatal(err)
	}
	if _, err := instance.Pin(ctxType.New(nil)); err != nil {
		b.Fatal(err)
	}

	ctx := &pinnedTestCtx{name: "mob", tick: 42}
	var resultBuf [2]luascript.Value
	opts := luascript.CallOptions{ResultBuffer: resultBuf[:0]}
	args := make([]luascript.Value, 1)

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		ctx.tick++
		args[0] = instance.NewHandle(ctxType, ctx)
		res, callErr := instance.Call(chunk, opts, args...)
		if callErr != nil {
			b.Fatal(callErr)
		}
		if res.First() != luascript.Bool(true) {
			b.Fatalf("unexpected result: %v", res.First())
		}
	}
}

func BenchmarkHandleBindingPinnedHandle(b *testing.B) {
	ctxType := newPinnedTestCtxType(b)
	chunk, err := luascript.Compile("bench_pinned_handle.lua", []byte(`
		return function(ctx)
			return ctx ~= nil
		end
	`), luascript.CompileOptions{})
	if err != nil {
		b.Fatal(err)
	}

	instance, err := luascript.NewVM(luascript.VMOptions{UncheckedBytecode: true})
	if err != nil {
		b.Fatal(err)
	}
	pinned, err := instance.NewPinnedHandle(ctxType)
	if err != nil {
		b.Fatal(err)
	}
	defer pinned.Release()

	ctx := &pinnedTestCtx{name: "mob", tick: 42}
	var resultBuf [2]luascript.Value
	opts := luascript.CallOptions{ResultBuffer: resultBuf[:0]}
	args := []luascript.Value{pinned.Value()}

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		ctx.tick++
		if err := pinned.Rebind(ctx); err != nil {
			b.Fatal(err)
		}
		res, callErr := instance.Call(chunk, opts, args...)
		if callErr != nil {
			b.Fatal(callErr)
		}
		if res.First() != luascript.Bool(true) {
			b.Fatalf("unexpected result: %v", res.First())
		}
	}
}
