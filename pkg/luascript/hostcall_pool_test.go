package luascript

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	rt "github.com/cafecito-games/luascript/internal/runtime"
)

func TestHostCallAllocationsFlatInCallCount(t *testing.T) {
	chunk, err := Compile("flat_allocs.lua", []byte(`
		return function(count, ping, handle)
			local total = 0
			for i = 1, count do
				total = total + ping(i, i + 1) + handle.value
			end
			return total
		end
	`), CompileOptions{})
	require.NoError(t, err)

	handleType, err := NewHandleType("Counter", HandleTypeOptions{
		Index: func(call *HostCall, field string) (Value, error) {
			if field == "value" {
				return Int(call.Receiver().(int64)), nil
			}
			return Nil(), nil
		},
	})
	require.NoError(t, err)

	var oneResult [1]Value
	pingFunc := Func("ping", func(call *HostCall) ([]Value, error) {
		left, argErr := call.ArgInt(0)
		if argErr != nil {
			return nil, argErr
		}
		right, argErr := call.ArgInt(1)
		if argErr != nil {
			return nil, argErr
		}
		oneResult[0] = Int(left + right)
		return oneResult[:], nil
	})
	handleVal := handleType.New(int64(7))

	measure := func(count int64) float64 {
		instance, vmErr := NewVM(VMOptions{Limits: DefaultLimits()})
		require.NoError(t, vmErr)
		// Warm up once so the reusable argument arena is already sized.
		_, callErr := instance.Call(chunk, CallOptions{}, Int(count), pingFunc, handleVal)
		require.NoError(t, callErr)
		return testing.AllocsPerRun(50, func() {
			_, runErr := instance.Call(chunk, CallOptions{}, Int(count), pingFunc, handleVal)
			if runErr != nil {
				t.Fatalf("Call failed: %v", runErr)
			}
		})
	}

	allocs10 := measure(10)
	allocs100 := measure(100)
	assert.InDelta(t, allocs10, allocs100, 1.0,
		"allocations per VM call should stay flat as host call count grows from 10 (%v) to 100 (%v)",
		allocs10, allocs100)
}

func TestNestedHostCallsIsolateArgsAndReceivers(t *testing.T) {
	type levelReceiver struct {
		level int
		label string
	}

	var instance *VM
	var levelType *HandleType
	var err error

	// Four levels deep: Lua -> host(level 1) -> Lua -> host(level 2) -> Lua -> host(level 3) -> Lua -> host(level 4).
	// Each level passes a distinct receiver and increasing argument counts so hostCallArgs grows mid-nesting.
	var luaCallbacks [4]rt.Value

	levelType, err = NewHandleType("Level", HandleTypeOptions{
		Methods: map[string]HostFunc{
			"enter": func(call *HostCall) ([]Value, error) {
				receiver, ok := call.Receiver().(*levelReceiver)
				require.True(t, ok, "expected *levelReceiver")

				level := receiver.level
				expectedArgCount := 1 + level*3 // self + level*3 ints
				argsBefore := call.Args()
				require.Len(t, argsBefore, expectedArgCount, "level %d args before nested call", level)
				for idx := 1; idx < expectedArgCount; idx++ {
					val, argErr := call.ArgInt(idx)
					require.NoError(t, argErr)
					assert.Equal(t, int64(level*100+idx), val)
				}

				slotBefore := call
				var innerResult int64
				if level < 4 {
					thread := instance.machine.Runtime().MainThread()
					nextFn := luaCallbacks[level]
					ret, callErr := rt.Call1(thread, nextFn)
					require.NoError(t, callErr)
					innerResult = ret.AsInt()
				}

				// After inner levels return, outer slot pointer, receiver, args, and quota charging remain intact.
				assert.Same(t, slotBefore, call)
				assert.Same(t, receiver, call.Receiver())
				for idx := 1; idx < expectedArgCount; idx++ {
					val, argErr := call.ArgInt(idx)
					require.NoError(t, argErr)
					assert.Equal(t, int64(level*100+idx), val, "level %d arg %d corrupted by nested call", level, idx)
				}
				call.ChargeExecution(5)
				return []Value{Int(innerResult + int64(level))}, nil
			},
		},
	})
	require.NoError(t, err)

	instance, err = NewVM(VMOptions{Limits: DefaultLimits()})
	require.NoError(t, err)

	chunk, err := Compile("nested_host_calls_run.lua", []byte(`
		return function(h1, h2, h3, h4)
			register(1, function()
				return h2:enter(201, 202, 203, 204, 205, 206)
			end)
			register(2, function()
				return h3:enter(301, 302, 303, 304, 305, 306, 307, 308, 309)
			end)
			register(3, function()
				return h4:enter(401, 402, 403, 404, 405, 406, 407, 408, 409, 410, 411, 412)
			end)
			return h1:enter(101, 102, 103)
		end
	`), CompileOptions{})
	require.NoError(t, err)

	registerFn := instance.machine.NewGoFunction("register", func(thread *rt.Thread, continuation *rt.GoCont) (rt.Cont, error) {
		rawArgs := continuation.Etc()
		if len(rawArgs) < 2 {
			return nil, fmt.Errorf("expected index and callback")
		}
		luaCallbacks[rawArgs[0].AsInt()] = rawArgs[1]
		return continuation.Next(), nil
	})

	h1 := levelType.New(&levelReceiver{level: 1, label: "L1"})
	h2 := levelType.New(&levelReceiver{level: 2, label: "L2"})
	h3 := levelType.New(&levelReceiver{level: 3, label: "L3"})
	h4 := levelType.New(&levelReceiver{level: 4, label: "L4"})

	instance.bridge.prepare(nil, nil, nil)
	envCapacity := envTableLayout(instance.machine, nil) + 1
	usage, _, evalErr := instance.machine.Call(
		context.Background(),
		chunk.unit,
		0,
		false,
		envCapacity,
		nil,
		func(env *rt.Table) error {
			instance.machine.Runtime().SetTable(env, rt.StringValue("register"), rt.FunctionValue(registerFn))
			return nil
		},
		func(buffer []rt.Value) ([]rt.Value, error) {
			instance.bridge.pendingArguments = []Value{h1, h2, h3, h4}
			return instance.bridge.buildPendingArguments(buffer)
		},
		instance.bridge.decodeResultsFn,
	)
	finalRes, finalErr := instance.bridge.finalizeResult(usage, nil, 0, evalErr)
	require.NoError(t, finalErr)
	// 1 + 2 + 3 + 4 = 10
	assert.Equal(t, Int(10), finalRes.First())
	assert.Equal(t, 0, instance.bridge.hostCallDepth)
	assert.Empty(t, instance.bridge.hostCallArgs)
}

func TestRetainedHostCallRemainsPoisonedAfterSlotReuse(t *testing.T) {
	instance, err := NewVM(VMOptions{Limits: DefaultLimits()})
	require.NoError(t, err)

	type item struct{ name string }
	var retainedFromFunc *HostCall
	var retainedFromIndex *HostCall
	var copiedFromFunc HostCall
	var copiedFromIndex HostCall

	itemType, err := NewHandleType("Item", HandleTypeOptions{
		Index: func(call *HostCall, field string) (Value, error) {
			if field == "capture" {
				retainedFromIndex = call
				copiedFromIndex = *call
				return String(call.Receiver().(*item).name), nil
			}
			return String("other:" + field), nil
		},
	})
	require.NoError(t, err)

	chunk, err := Compile("retain_reuse.lua", []byte(`
		return function(f1, f2, h)
			local a = f1("first", 1)
			local b = f2("second", 2)
			local c = h.capture
			local d = h.other
			return a, b, c, d
		end
	`), CompileOptions{})
	require.NoError(t, err)

	var stashedArgs []Value
	f1 := Func("f1", func(call *HostCall) ([]Value, error) {
		retainedFromFunc = call
		copiedFromFunc = *call
		stashedArgs = call.Args()
		return []Value{Int(1)}, nil
	})
	f2 := Func("f2", func(call *HostCall) ([]Value, error) {
		// Same slot reused within the same VM.Call for sibling calls.
		assert.Same(t, retainedFromFunc, call)
		assert.Equal(t, String("second"), call.Arg(0))
		return []Value{Int(2)}, nil
	})

	type testContextKey struct{}
	callCtx := context.WithValue(context.Background(), testContextKey{}, "active")

	res1, err := instance.Call(chunk, CallOptions{Context: callCtx}, f1, f2, itemType.New(&item{name: "sword"}))
	require.NoError(t, err)
	require.NotNil(t, retainedFromFunc)
	require.NotNil(t, retainedFromIndex)
	// Stashed Args() copy remains intact and does not crash.
	assert.Equal(t, []Value{String("first"), Int(1)}, stashedArgs)
	assert.Equal(t, 0, instance.bridge.hostCallDepth)
	assert.Empty(t, instance.bridge.hostCallArgs)

	// After slot reuse and call completion, retained pointers and value copies are poisoned and cleared.
	for _, retained := range []*HostCall{retainedFromFunc, retainedFromIndex} {
		retained.ChargeExecution(1_000_000_000)
		retained.ChargeMemory(1_000_000_000)
		retained.Renew()
		assert.Equal(t, context.Background(), retained.Context())
		assert.Nil(t, retained.Receiver())
		assert.Nil(t, retained.Args())
		assert.Equal(t, Nil(), retained.Arg(0))
		assert.True(t, retained.NewHandle(itemType, &item{name: "late"}).IsNil())
	}
	for _, copied := range []*HostCall{&copiedFromFunc, &copiedFromIndex} {
		copied.ChargeExecution(1_000_000_000)
		copied.ChargeMemory(1_000_000_000)
		copied.Renew()
		assert.Equal(t, context.Background(), copied.Context())
		assert.True(t, copied.NewHandle(itemType, &item{name: "late"}).IsNil())
	}

	// During a subsequent VM.Call, the root HostCall slot is reused across calls
	// while copied stale HostCall values remain poisoned and must not bill the later call.
	laterChunk, err := Compile("later.lua", []byte(`return function(f) return f() end`), CompileOptions{})
	require.NoError(t, err)

	baselineFn := Func("baseline", func(*HostCall) ([]Value, error) {
		return []Value{Int(42)}, nil
	})
	baselineRes, err := instance.Call(laterChunk, CallOptions{}, baselineFn)
	require.NoError(t, err)

	probeFn := Func("probe", func(call *HostCall) ([]Value, error) {
		assert.Same(t, retainedFromFunc, call)
		assert.Same(t, retainedFromIndex, call)
		copiedFromFunc.ChargeExecution(1_000_000_000)
		copiedFromFunc.ChargeMemory(1_000_000_000)
		copiedFromFunc.Renew()
		assert.True(t, copiedFromFunc.NewHandle(itemType, &item{name: "late"}).IsNil())
		copiedFromIndex.ChargeExecution(1_000_000_000)
		copiedFromIndex.ChargeMemory(1_000_000_000)
		copiedFromIndex.Renew()
		assert.True(t, copiedFromIndex.NewHandle(itemType, &item{name: "late"}).IsNil())
		return []Value{Int(42)}, nil
	})
	probeRes, err := instance.Call(laterChunk, CallOptions{}, probeFn)
	require.NoError(t, err)
	assert.Equal(t, Int(42), probeRes.First())
	assert.Equal(t, baselineRes.Usage.ExecutionUnits, probeRes.Usage.ExecutionUnits)
	assert.Equal(t, baselineRes.Usage.MemoryBytes, probeRes.Usage.MemoryBytes)
	assert.Positive(t, res1.Usage.ExecutionUnits)
}

func TestPanickingHostCallbacksReleasePoolSlots(t *testing.T) {
	t.Run("plain panic across all callback kinds", func(t *testing.T) {
		instance, err := NewVM(VMOptions{Limits: DefaultLimits()})
		require.NoError(t, err)

		shouldPanic := true
		handleType, err := NewHandleType("PanicHandle", HandleTypeOptions{
			Index: func(call *HostCall, field string) (Value, error) {
				if shouldPanic {
					panic("index panic")
				}
				return String("field:" + field), nil
			},
			IndexInt: func(call *HostCall, index int64) (Value, error) {
				if shouldPanic {
					panic("indexInt panic")
				}
				return Int(index * 10), nil
			},
			Len: func(call *HostCall) (int64, error) {
				if shouldPanic {
					panic("len panic")
				}
				return 3, nil
			},
			Iterate: func(call *HostCall, previousKey Value) (Value, Value, error) {
				if shouldPanic {
					panic("iterate panic")
				}
				if previousKey.IsNil() {
					return String("k"), Int(1), nil
				}
				return Nil(), Nil(), nil
			},
		})
		require.NoError(t, err)

		panicFunc := Func("boom", func(call *HostCall) ([]Value, error) {
			if shouldPanic {
				panic("func panic")
			}
			val, argErr := call.ArgInt(0)
			if argErr != nil {
				return nil, argErr
			}
			return []Value{Int(val + 1)}, nil
		})

		scripts := []struct {
			name   string
			source string
		}{
			{name: "func", source: `return function(f, h) return f(10, 20) end`},
			{name: "index", source: `return function(f, h) return h.foo end`},
			{name: "index_int", source: `return function(f, h) return h[2] end`},
			{name: "len", source: `return function(f, h) return #h end`},
			{name: "pairs", source: `return function(f, h) for k, v in pairs(h) do return k, v end end`},
		}

		for _, script := range scripts {
			chunk, compileErr := Compile(script.name+".lua", []byte(script.source), CompileOptions{})
			require.NoError(t, compileErr)

			shouldPanic = true
			_, panicErr := instance.Call(chunk, CallOptions{}, panicFunc, handleType.New("receiver"))
			var hostPanic *PanicError
			require.ErrorAs(t, panicErr, &hostPanic, "case %s", script.name)
			assert.Equal(t, 0, instance.bridge.hostCallDepth, "depth leaked on %s panic", script.name)
			assert.Empty(t, instance.bridge.hostCallArgs, "args leaked on %s panic", script.name)

			shouldPanic = false
			res, okErr := instance.Call(chunk, CallOptions{}, panicFunc, handleType.New("receiver"))
			require.NoError(t, okErr, "subsequent call after %s panic should succeed", script.name)
			assert.NotEqual(t, Nil(), res.First())
			assert.Equal(t, 0, instance.bridge.hostCallDepth)
			assert.Empty(t, instance.bridge.hostCallArgs)
		}
	})

	t.Run("ContextTerminationError releases slot", func(t *testing.T) {
		instance, err := NewVM(VMOptions{Limits: DefaultLimits()})
		require.NoError(t, err)

		chunk, err := Compile("term_panic.lua", []byte(`return function(f) return f(1, 2, 3) end`), CompileOptions{})
		require.NoError(t, err)

		exhaust := true
		fn := Func("charge", func(call *HostCall) ([]Value, error) {
			if exhaust {
				call.ChargeExecution(DefaultMaxExecutionUnits)
			}
			first, argErr := call.ArgInt(0)
			if argErr != nil {
				return nil, argErr
			}
			return []Value{Int(first)}, nil
		})

		_, termErr := instance.Call(chunk, CallOptions{}, fn)
		require.ErrorIs(t, termErr, ErrExecutionLimitExceeded)
		assert.Equal(t, 0, instance.bridge.hostCallDepth)
		assert.Empty(t, instance.bridge.hostCallArgs)

		exhaust = false
		res, okErr := instance.Call(chunk, CallOptions{}, fn)
		require.NoError(t, okErr)
		assert.Equal(t, Int(1), res.First())
		assert.Equal(t, 0, instance.bridge.hostCallDepth)
		assert.Empty(t, instance.bridge.hostCallArgs)
	})
}

func TestHostCallPoolPreservesDeterministicUsageAcrossCalls(t *testing.T) {
	instance, err := NewVM(VMOptions{Limits: DefaultLimits()})
	require.NoError(t, err)

	chunk, err := Compile("usage_determinism.lua", []byte(`
		return function(f, h)
			local total = 0
			for i = 1, 10 do
				total = total + f(i, i + 1, "arg") + h.bonus
			end
			return total
		end
	`), CompileOptions{})
	require.NoError(t, err)

	handleType, err := NewHandleType("Bonus", HandleTypeOptions{
		Index: func(call *HostCall, field string) (Value, error) {
			if field == "bonus" {
				return Int(call.Receiver().(int64)), nil
			}
			return Nil(), nil
		},
	})
	require.NoError(t, err)

	fn := Func("add", func(call *HostCall) ([]Value, error) {
		left, argErr := call.ArgInt(0)
		if argErr != nil {
			return nil, argErr
		}
		right, argErr := call.ArgInt(1)
		if argErr != nil {
			return nil, argErr
		}
		return []Value{Int(left + right)}, nil
	})
	handleVal := handleType.New(int64(5))

	freshVM, err := NewVM(VMOptions{Limits: DefaultLimits()})
	require.NoError(t, err)
	freshRes1, err := instance.Call(chunk, CallOptions{}, fn, handleVal)
	require.NoError(t, err)
	freshRes2, err := freshVM.Call(chunk, CallOptions{}, fn, handleVal)
	require.NoError(t, err)
	assert.Equal(t, freshRes1.First(), freshRes2.First())
	assert.Equal(t, freshRes1.Usage.ExecutionUnits, freshRes2.Usage.ExecutionUnits)
	assert.Equal(t, freshRes1.Usage.MemoryBytes, freshRes2.Usage.MemoryBytes)

	warmedRes, err := instance.Call(chunk, CallOptions{}, fn, handleVal)
	require.NoError(t, err)
	for run := range 5 {
		res, runErr := instance.Call(chunk, CallOptions{}, fn, handleVal)
		require.NoError(t, runErr)
		assert.Equal(t, warmedRes.First(), res.First(), "run %d result mismatch", run)
		assert.Equal(t, warmedRes.Usage.ExecutionUnits, res.Usage.ExecutionUnits, "run %d execution units drifted", run)
		assert.Equal(t, warmedRes.Usage.MemoryBytes, res.Usage.MemoryBytes, "run %d memory bytes drifted", run)
	}
}

func TestHostCallPoolZeroAllocsAcrossCalls(t *testing.T) {
	type unit struct {
		hp     int64
		shield int64
	}
	type world struct {
		self *unit
		tick int64
	}

	unitType, err := NewHandleType("Unit", HandleTypeOptions{
		Index: func(call *HostCall, field string) (Value, error) {
			u := call.Receiver().(*unit)
			switch field {
			case "hp":
				return Int(u.hp), nil
			case "shield":
				return Int(u.shield), nil
			default:
				return Nil(), nil
			}
		},
		IndexInt: func(call *HostCall, index int64) (Value, error) {
			u := call.Receiver().(*unit)
			return Int(u.hp + index), nil
		},
		Len: func(*HostCall) (int64, error) {
			return 2, nil
		},
	})
	require.NoError(t, err)

	worldType, err := NewHandleType("World", HandleTypeOptions{
		Index: func(call *HostCall, field string) (Value, error) {
			w := call.Receiver().(*world)
			switch field {
			case "self":
				return call.NewHandle(unitType, w.self), nil
			case "tick":
				return Int(w.tick), nil
			default:
				return Nil(), nil
			}
		},
	})
	require.NoError(t, err)

	var oneResult [1]Value
	addFn := Func("add", func(call *HostCall) ([]Value, error) {
		a, argErr := call.ArgInt(0)
		if argErr != nil {
			return nil, argErr
		}
		b, argErr := call.ArgInt(1)
		if argErr != nil {
			return nil, argErr
		}
		oneResult[0] = Int(a + b)
		return oneResult[:], nil
	})

	chunk, err := Compile("zero_alloc_hostcall.lua", []byte(`
		return function(w, add)
			local u = w.self
			return add(u.hp + u.shield, u[1] + #u + w.tick)
		end
	`), CompileOptions{})
	require.NoError(t, err)

	instance, err := NewVM(VMOptions{Limits: DefaultLimits()})
	require.NoError(t, err)

	pinnedAdd, err := instance.Pin(addFn)
	require.NoError(t, err)

	state := &world{
		self: &unit{hp: 30, shield: 12},
		tick: 5,
	}
	var argBuf [2]Value
	var resultBuf [1]Value

	runOnce := func() (EvalResult, error) {
		argBuf[0] = instance.NewHandle(worldType, state)
		argBuf[1] = pinnedAdd
		return instance.Call(chunk, CallOptions{ResultBuffer: resultBuf[:0]}, argBuf[:]...)
	}

	// Warm up VM pools and handle metatables.
	res, err := runOnce()
	require.NoError(t, err)
	assert.Equal(t, Int(30+12+31+2+5), res.First())

	allocs := testing.AllocsPerRun(100, func() {
		callRes, callErr := runOnce()
		if callErr != nil {
			t.Fatalf("Call failed: %v", callErr)
		}
		if callRes.First() != Int(80) {
			t.Fatalf("unexpected result: %v", callRes.First())
		}
	})
	assert.Zero(t, allocs, "handle field accesses and host calls should allocate 0 allocs/op across VM.Call")
}

func TestNestedHostCallsReuseSlotsAcrossVMCalls(t *testing.T) {
	type levelState struct {
		level int
	}

	var instance *VM
	var luaCallbacks [3]rt.Value
	var seenSlots [2][3]*HostCall
	var runIndex int

	levelType, err := NewHandleType("NestedLevel", HandleTypeOptions{
		Methods: map[string]HostFunc{
			"enter": func(call *HostCall) ([]Value, error) {
				state := call.Receiver().(*levelState)
				level := state.level
				seenSlots[runIndex][level-1] = call

				argVal, argErr := call.ArgInt(1)
				if argErr != nil {
					return nil, argErr
				}
				assert.Equal(t, int64(level*10), argVal)

				var inner int64
				if level < 3 {
					thread := instance.machine.Runtime().MainThread()
					ret, callErr := rt.Call1(thread, luaCallbacks[level])
					if callErr != nil {
						return nil, callErr
					}
					inner = ret.AsInt()
				}

				// Outer receiver and args remain intact after nested callback returns.
				assert.Same(t, state, call.Receiver())
				afterVal, argErr := call.ArgInt(1)
				if argErr != nil {
					return nil, argErr
				}
				assert.Equal(t, int64(level*10), afterVal)
				return []Value{Int(inner + int64(level))}, nil
			},
		},
	})
	require.NoError(t, err)

	instance, err = NewVM(VMOptions{Limits: DefaultLimits()})
	require.NoError(t, err)

	chunk, err := Compile("nested_reuse_across_calls.lua", []byte(`
		return function(h1, h2, h3)
			register(1, function() return h2:enter(20) end)
			register(2, function() return h3:enter(30) end)
			return h1:enter(10)
		end
	`), CompileOptions{})
	require.NoError(t, err)

	registerFn := instance.machine.NewGoFunction("register", func(thread *rt.Thread, continuation *rt.GoCont) (rt.Cont, error) {
		rawArgs := continuation.Etc()
		luaCallbacks[rawArgs[0].AsInt()] = rawArgs[1]
		return continuation.Next(), nil
	})

	h1 := levelType.New(&levelState{level: 1})
	h2 := levelType.New(&levelState{level: 2})
	h3 := levelType.New(&levelState{level: 3})

	for run := range 2 {
		runIndex = run
		instance.bridge.prepare(nil, nil, nil)
		envCapacity := envTableLayout(instance.machine, nil) + 1
		usage, _, evalErr := instance.machine.Call(
			context.Background(),
			chunk.unit,
			0,
			false,
			envCapacity,
			nil,
			func(env *rt.Table) error {
				instance.machine.Runtime().SetTable(env, rt.StringValue("register"), rt.FunctionValue(registerFn))
				return nil
			},
			func(buffer []rt.Value) ([]rt.Value, error) {
				instance.bridge.pendingArguments = []Value{h1, h2, h3}
				return instance.bridge.buildPendingArguments(buffer)
			},
			instance.bridge.decodeResultsFn,
		)
		res, finalErr := instance.bridge.finalizeResult(usage, nil, 0, evalErr)
		require.NoError(t, finalErr)
		assert.Equal(t, Int(6), res.First())
		assert.Equal(t, 0, instance.bridge.hostCallDepth)
		assert.Empty(t, instance.bridge.hostCallArgs)
	}

	// All 3 nesting depths reuse the exact same HostCall slots across VM.Call invocations.
	for depth := range 3 {
		require.NotNil(t, seenSlots[0][depth])
		assert.Same(t, seenSlots[0][depth], seenSlots[1][depth], "depth %d slot not reused across VM.Call", depth)
	}
}

func TestResetHostCallPoolTrimsOversizedNestedSlotsAndCleansActiveDepth(t *testing.T) {
	instance, err := NewVM(VMOptions{Limits: DefaultLimits()})
	require.NoError(t, err)

	bridge := instance.bridge
	runtimeInstance := instance.machine.Runtime()

	// Acquire more than maxNestedHostCallsCacheCap nested slots without releasing them.
	acquired := make([]*HostCall, 0, maxNestedHostCallsCacheCap+5)
	for range maxNestedHostCallsCacheCap + 5 {
		acquired = append(acquired, bridge.acquireHostCall(runtimeInstance, nil, nil, nil))
	}
	assert.Equal(t, maxNestedHostCallsCacheCap+5, bridge.hostCallDepth)
	assert.Greater(t, cap(bridge.nestedHostCalls), maxNestedHostCallsCacheCap)

	bridge.resetHostCallPool()

	assert.Equal(t, 0, bridge.hostCallDepth)
	assert.Nil(t, bridge.nestedHostCalls)
	for index, slot := range acquired {
		assert.Nil(t, slot.bridge, "slot %d bridge not cleared", index)
		assert.Zero(t, slot.callGeneration, "slot %d generation not cleared", index)
		assert.False(t, slot.internal.IsValid(), "slot %d internal not invalidated", index)
	}
}
