package runtime

import (
	"io"
	"math"
	"strings"
	"testing"
	"unsafe"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGoContReleaseFewerArgsThanDeclared(t *testing.T) {
	r := New(io.Discard)
	mt := r.MainThread()
	env := r.GlobalEnv()

	SolemnlyDeclareCompliance(
		ComplyCpuSafe|ComplyMemSafe,
		r.SetEnvGoFunc(env, "fourArgFn", func(t *Thread, c *GoCont) (Cont, error) {
			return c.PushingNext1(t.Runtime, IntValue(int64(c.NArgs()))), nil
		}, 4, false, NoYieldAcross),
	)

	chunk, err := r.CompileAndLoadLuaChunk("test", []byte(`
		local total = 0
		for i = 1, 2000 do
			total = total + fourArgFn(1)
		end
		return total
	`), TableValue(env))
	require.NoError(t, err)

	ctx, err := mt.CallContext(RuntimeContextDef{
		HardLimits: RuntimeResources{Cpu: 100000, Memory: 4096},
	}, func() error {
		term := NewTerminationWith(nil, 1, false)
		if callErr := Call(mt, FunctionValue(chunk), nil, term); callErr != nil {
			return callErr
		}
		assert.Equal(t, IntValue(2000), term.Get(0))
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, uint64(0), ctx.UsedResources().Memory)
}

func TestProtectedCallReleasesMemoryQuota(t *testing.T) {
	r := New(io.Discard)
	mt := r.MainThread()
	env := r.GlobalEnv()

	SolemnlyDeclareCompliance(
		ComplyCpuSafe|ComplyMemSafe,
		r.SetEnvGoFunc(env, "pcall", func(t *Thread, c *GoCont) (Cont, error) {
			return t.ProtectedCall("pcall", c.Arg(0), c.Etc(), nil, c.Next()), nil
		}, 1, true),
	)

	chunk, err := r.CompileAndLoadLuaChunk("test", []byte(`
		local function okfn(x) return x, x + 1, x + 2 end
		local sum = 0
		for i = 1, 2000 do
			local ok, a, b, c = pcall(okfn, i)
			if ok then
				sum = sum + a + b + c
			end
		end
		return sum
	`), TableValue(env))
	require.NoError(t, err)

	ctx, err := mt.CallContext(RuntimeContextDef{
		HardLimits: RuntimeResources{Cpu: 200000, Memory: 4096},
	}, func() error {
		term := NewTerminationWith(nil, 1, false)
		return Call(mt, FunctionValue(chunk), nil, term)
	})
	require.NoError(t, err)
	assert.Equal(t, uint64(unsafe.Sizeof(Closure{})), ctx.UsedResources().Memory)
}

func TestProtectedCallInvokesHandlerOnNonCallableAndStackOverflow(t *testing.T) {
	r := New(io.Discard)
	mt := r.MainThread()
	env := r.GlobalEnv()

	SolemnlyDeclareCompliance(
		ComplyCpuSafe|ComplyMemSafe,
		r.SetEnvGoFunc(env, "xpcall", func(t *Thread, c *GoCont) (Cont, error) {
			handler, err := c.CallableArg(1)
			if err != nil {
				return nil, err
			}
			return t.ProtectedCall("xpcall", c.Arg(0), c.Etc(), handler, c.Next()), nil
		}, 2, true),
	)

	// Non-callable target must invoke the message handler.
	nonCallableChunk, err := r.CompileAndLoadLuaChunk("noncallable", []byte(`
		local handled = false
		local ok, msg = xpcall(123, function(e)
			handled = true
			return "handled:" .. e
		end)
		return ok, handled, msg
	`), TableValue(env))
	require.NoError(t, err)

	term := NewTerminationWith(nil, 3, false)
	require.NoError(t, Call(mt, FunctionValue(nonCallableChunk), nil, term))
	assert.Equal(t, BoolValue(false), term.Get(0))
	assert.Equal(t, BoolValue(true), term.Get(1))
	assert.Contains(t, term.Get(2).AsString(), "handled:")
	assert.Contains(t, term.Get(2).AsString(), "attempt to call a number value")

	// Stack overflow on nested xpcall must invoke the message handler.
	overflowChunk, err := r.CompileAndLoadLuaChunk("overflow", []byte(`
		local handlerCalled = 0
		local lastMsg = ""
		local function handler(e)
			handlerCalled = handlerCalled + 1
			return "overflow_handled:" .. e
		end
		local function recurse()
			local ok, msg = xpcall(recurse, handler)
			if not ok then
				lastMsg = msg
			end
			return ok
		end
		recurse()
		return handlerCalled, lastMsg
	`), TableValue(env))
	require.NoError(t, err)

	term2 := NewTerminationWith(nil, 2, false)
	require.NoError(t, Call(mt, FunctionValue(overflowChunk), nil, term2))
	assert.Equal(t, IntValue(1), term2.Get(0))
	assert.Contains(t, term2.Get(1).AsString(), "overflow_handled:")
	assert.Contains(t, term2.Get(1).AsString(), "stack overflow")
	assert.Equal(t, 0, mt.protectedCallDepth)

	// Error continuation on xpcall failure must be charged before allocation and released on return.
	noopHandler := r.NewGoFunction(func(_ *Thread, c *GoCont) (Cont, error) {
		return c.Next(), nil
	}, "noopHandler", 0, false, NoYieldAcross)
	noopHandler.SolemnlyDeclareCompliance(ComplyCpuSafe | ComplyMemSafe)

	tightLimit := uint64(unsafe.Sizeof(protectedCall{}) + unsafe.Sizeof(GoCont{}) + 1)
	_, tightErr := mt.CallContext(RuntimeContextDef{
		HardLimits: RuntimeResources{Cpu: 1000, Memory: tightLimit},
	}, func() error {
		term := NewTerminationWith(nil, 2, false)
		cont := mt.ProtectedCall("xpcall", IntValue(123), nil, noopHandler, term)
		return mt.RunContinuation(cont)
	})
	require.Error(t, tightErr)
	var termErr ContextTerminationError
	require.ErrorAs(t, tightErr, &termErr)
	assert.Equal(t, TerminationMemoryLimit, termErr.Kind())

	ctx, err := mt.CallContext(RuntimeContextDef{
		HardLimits: RuntimeResources{Cpu: 1000, Memory: 4096},
	}, func() error {
		term := NewTerminationWith(nil, 2, false)
		cont := mt.ProtectedCall("xpcall", IntValue(123), nil, noopHandler, term)
		return mt.RunContinuation(cont)
	})
	require.NoError(t, err)
	assert.Equal(t, uint64(0), ctx.UsedResources().Memory)
}

func TestLuaContAccAndExpandVarargsReleaseMemory(t *testing.T) {
	r := New(io.Discard)
	mt := r.MainThread()
	env := r.GlobalEnv()

	chunk, err := r.CompileAndLoadLuaChunk("vararg_loop", []byte(`
		local function multi() return 1, 2, 3, 4, 5 end
		local function pass(...) return ... end
		local total = 0
		for i = 1, 2000 do
			local a, b = pass(multi())
			total = total + a + b
		end
		return total
	`), TableValue(env))
	require.NoError(t, err)

	ctx, err := mt.CallContext(RuntimeContextDef{
		HardLimits: RuntimeResources{Cpu: 300000, Memory: 4096},
	}, func() error {
		term := NewTerminationWith(nil, 1, false)
		if callErr := Call(mt, FunctionValue(chunk), nil, term); callErr != nil {
			return callErr
		}
		assert.Equal(t, IntValue(6000), term.Get(0))
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, uint64(2*unsafe.Sizeof(Closure{})), ctx.UsedResources().Memory)

	// Slow-path vararg table expansion (n > array len) must also release transient memory.
	slowChunk, err := r.CompileAndLoadLuaChunk("vararg_slow", []byte(`
		local function expand(...t)
			t[3] = 30
			t[4] = 40
			t.n = 4
			local sum = 0
			for i = 1, 500 do
				local a, b, c, d = ...
				sum = sum + a + b + c + d
			end
			return sum
		end
		return expand(10, 20)
	`), TableValue(env))
	require.NoError(t, err)

	_, err = mt.CallContext(RuntimeContextDef{
		HardLimits: RuntimeResources{Cpu: 200000, Memory: 8192},
	}, func() error {
		term := NewTerminationWith(nil, 1, false)
		if callErr := Call(mt, FunctionValue(slowChunk), nil, term); callErr != nil {
			return callErr
		}
		assert.Equal(t, IntValue(50000), term.Get(0))
		return nil
	})
	require.NoError(t, err)
}

func TestNumericForLoopWithNaNTerminatesInZeroIterations(t *testing.T) {
	r := New(io.Discard)
	mt := r.MainThread()
	env := r.GlobalEnv()

	chunk, err := r.CompileAndLoadLuaChunk("nan_for", []byte(`
		local nan = 0 / 0
		local count = 0
		for i = nan, 10, 1 do count = count + 1 end
		for i = nan, 10, -1 do count = count + 1 end
		for i = 1, nan, 1 do count = count + 1 end
		for i = 10, nan, -1 do count = count + 1 end
		for i = 1.0, nan, 1.0 do count = count + 1 end
		for i = 10.0, nan, -1.0 do count = count + 1 end
		for i = 1, 10, nan do count = count + 1 end
		for i = 1.0, 10.0, nan do count = count + 1 end
		for i = nan, nan, nan do count = count + 1 end
		return count
	`), TableValue(env))
	require.NoError(t, err)

	_, err = mt.CallContext(RuntimeContextDef{
		HardLimits: RuntimeResources{Cpu: 10000, Memory: 65536},
	}, func() error {
		term := NewTerminationWith(nil, 1, false)
		if callErr := Call(mt, FunctionValue(chunk), nil, term); callErr != nil {
			return callErr
		}
		assert.Equal(t, IntValue(0), term.Get(0))
		return nil
	})
	require.NoError(t, err)
}

func TestCleanupCloseStackContinuesAfterMissingCloseAndZeroesSlots(t *testing.T) {
	r := New(io.Discard)
	mt := r.MainThread()

	outerClosed := false
	var outerReceivedErr Value
	outerMeta := r.NewTable()
	r.SetEnvGoFunc(outerMeta, "__close", func(_ *Thread, c *GoCont) (Cont, error) {
		outerClosed = true
		if c.NArgs() >= 2 {
			outerReceivedErr = c.Arg(1)
		}
		return c.Next(), nil
	}, 2, false)
	outer := r.NewTable()
	outer.SetMetatable(outerMeta)

	innerMeta := r.NewTable()
	r.SetEnvGoFunc(innerMeta, "__close", func(_ *Thread, c *GoCont) (Cont, error) {
		return c.Next(), nil
	}, 2, false)
	inner := r.NewTable()
	inner.SetMetatable(innerMeta)

	require.NoError(t, mt.pushToBeClosed(TableValue(outer)))
	require.NoError(t, mt.pushToBeClosed(TableValue(inner)))

	// Remove __close metamethod on inner before scope exit.
	r.SetTable(innerMeta, StringValue("__close"), NilValue)

	backing := mt.stack[:cap(mt.stack)]
	err := mt.cleanupCloseStack(nil, 0, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing a __close metamethod")
	assert.True(t, outerClosed, "outer <close> variable must still be closed")
	assert.False(t, outerReceivedErr.IsNil(), "outer __close must receive the error from inner")
	assert.Equal(t, 0, mt.size())
	assert.True(t, backing[0].IsNil(), "popped closeStack slot 0 must be zeroed")
	assert.True(t, backing[1].IsNil(), "popped closeStack slot 1 must be zeroed")

	// Verify truncate also zeroes cleared slots.
	require.NoError(t, mt.pushToBeClosed(TableValue(outer)))
	backing2 := mt.stack[:cap(mt.stack)]
	mt.truncate(0)
	assert.Equal(t, 0, mt.size())
	assert.True(t, backing2[0].IsNil(), "truncated closeStack slot must be zeroed")
}

func TestCallContextRecoversBeforePopContextAndTruncatesCloseStack(t *testing.T) {
	r := New(io.Discard)
	mt := r.MainThread()

	meta := r.NewTable()
	r.SetEnvGoFunc(meta, "__close", func(_ *Thread, c *GoCont) (Cont, error) {
		return c.Next(), nil
	}, 2, false)
	closable := r.NewTable()
	closable.SetMetatable(meta)

	// Nested CallContext where both inner and outer hit the exact same CPU limit:
	// inner must truncate closeStack before PopContext propagates termination to outer.
	_, outerErr := mt.CallContext(RuntimeContextDef{
		HardLimits: RuntimeResources{Cpu: 50},
	}, func() error {
		_, innerErr := mt.CallContext(RuntimeContextDef{
			HardLimits: RuntimeResources{Cpu: 50},
		}, func() error {
			require.NoError(t, mt.pushToBeClosed(TableValue(closable)))
			mt.RequireCPU(50)
			return nil
		})
		return innerErr
	})
	require.Error(t, outerErr)
	assert.Equal(t, 0, mt.size(), "closeStack must be truncated even when parent PopContext panics")

	// Non-quota panic must truncate closeStack and restore context stack before propagating.
	func() {
		defer func() {
			rec := recover()
			assert.Equal(t, "unexpected panic", rec)
		}()
		_, _ = mt.CallContext(RuntimeContextDef{
			HardLimits: RuntimeResources{Cpu: 50},
		}, func() error {
			require.NoError(t, mt.pushToBeClosed(TableValue(closable)))
			panic("unexpected panic")
		})
	}()
	assert.Equal(t, 0, mt.size())
	assert.Nil(t, mt.Parent())
}

func TestErrorAddContextNonPositiveLevels(t *testing.T) {
	r := New(io.Discard)
	mt := r.MainThread()
	env := r.GlobalEnv()

	r.SetEnvGoFunc(env, "raise", func(_ *Thread, c *GoCont) (Cont, error) {
		level, err := c.IntArg(0)
		if err != nil {
			return nil, err
		}
		rtErr := NewError(StringValue("boom")).AddContext(c.Next(), ClampToInt(level))
		return nil, rtErr
	}, 1, false)

	for _, level := range []int{0, -1, -5} {
		chunk, err := r.CompileAndLoadLuaChunk("@myfile.lua", []byte("local r = raise(...)\nreturn r"), TableValue(env))
		require.NoError(t, err)
		callErr := Call(mt, FunctionValue(chunk), []Value{IntValue(int64(level))}, NewTerminationWith(nil, 0, false))
		require.Error(t, callErr)
		assert.Equal(t, "boom", ErrorValue(callErr).AsString(), "level %d should omit file/line prefix", level)
	}

	chunk1, err := r.CompileAndLoadLuaChunk("@myfile.lua", []byte("local r = raise(1)\nreturn r"), TableValue(env))
	require.NoError(t, err)
	callErr1 := Call(mt, FunctionValue(chunk1), nil, NewTerminationWith(nil, 0, false))
	require.Error(t, callErr1)
	assert.True(t, strings.HasPrefix(ErrorValue(callErr1).AsString(), "myfile.lua:1: boom"),
		"level 1 should attach context, got %q", ErrorValue(callErr1).AsString())

	// Unhandled runtime error (via addNearestLuaContext) should also attach file/line context.
	chunkRuntime, err := r.CompileAndLoadLuaChunk("@myfile.lua", []byte("local x = nil\nreturn x()"), TableValue(env))
	require.NoError(t, err)
	callErr2 := Call(mt, FunctionValue(chunkRuntime), nil, NewTerminationWith(nil, 0, false))
	require.Error(t, callErr2)
	assert.True(t, strings.HasPrefix(ErrorValue(callErr2).AsString(), "myfile.lua:2: "),
		"runtime error should attach file/line context, got %q", ErrorValue(callErr2).AsString())
}

func TestSetIndexChecksNewIndexBeforeNilAndNaN(t *testing.T) {
	r := New(io.Discard)
	mt := r.MainThread()

	var recordedKeys []Value
	var recordedVals []Value
	meta := r.NewTable()
	r.SetEnvGoFunc(meta, "__newindex", func(_ *Thread, c *GoCont) (Cont, error) {
		recordedKeys = append(recordedKeys, c.Arg(1))
		recordedVals = append(recordedVals, c.Arg(2))
		return c.Next(), nil
	}, 3, false)

	tbl := r.NewTable()
	tbl.SetMetatable(meta)
	require.NoError(t, SetIndex(mt, TableValue(tbl), NilValue, IntValue(1)))
	require.NoError(t, SetIndex(mt, TableValue(tbl), FloatValue(math.NaN()), IntValue(2)))

	ud := NewUserData("payload", meta)
	require.NoError(t, SetIndex(mt, UserDataValue(ud), NilValue, IntValue(3)))
	require.NoError(t, SetIndex(mt, UserDataValue(ud), FloatValue(math.NaN()), IntValue(4)))

	require.Len(t, recordedKeys, 4)
	assert.True(t, recordedKeys[0].IsNil())
	assert.True(t, recordedKeys[1].IsNaN())
	assert.True(t, recordedKeys[2].IsNil())
	assert.True(t, recordedKeys[3].IsNaN())
	assert.Equal(t, []Value{IntValue(1), IntValue(2), IntValue(3), IntValue(4)}, recordedVals)

	// Without __newindex, plain tables still reject nil and NaN keys.
	plain := r.NewTable()
	require.ErrorIs(t, SetIndex(mt, TableValue(plain), NilValue, IntValue(1)), errTableIndexIsNil)
	require.ErrorIs(t, SetIndex(mt, TableValue(plain), FloatValue(math.NaN()), IntValue(1)), errTableIndexIsNaN)
}

func TestUnaryMetamethodsReceiveTwoArgs(t *testing.T) {
	r := New(io.Discard)
	mt := r.MainThread()
	env := r.GlobalEnv()

	chunk, err := r.CompileAndLoadLuaChunk("unary_meta", []byte(`
		local results = {}
		local t = {}
		local function record(name)
			return function(a, b)
				results[name] = (a == t and b == t)
				return 7
			end
		end
		return t, record, results
	`), TableValue(env))
	require.NoError(t, err)

	term := NewTerminationWith(nil, 3, false)
	require.NoError(t, Call(mt, FunctionValue(chunk), nil, term))
	tbl := term.Get(0).AsTable()
	recordFn := term.Get(1)
	results := term.Get(2).AsTable()

	meta := r.NewTable()
	for _, mm := range []string{"__len", "__unm", "__bnot"} {
		fn, callErr := Call1(mt, recordFn, StringValue(mm))
		require.NoError(t, callErr)
		r.SetTable(meta, StringValue(mm), fn)
	}
	tbl.SetMetatable(meta)

	lenVal, err := Len(mt, TableValue(tbl))
	require.NoError(t, err)
	assert.Equal(t, IntValue(7), lenVal)

	unmVal, err := unaryArithFallback(mt, metaUnm, TableValue(tbl))
	require.NoError(t, err)
	assert.Equal(t, IntValue(7), unmVal)

	bnotVal, err := bnot(mt, TableValue(tbl))
	require.NoError(t, err)
	assert.Equal(t, IntValue(7), bnotVal)

	assert.Equal(t, BoolValue(true), results.Get(StringValue("__len")))
	assert.Equal(t, BoolValue(true), results.Get(StringValue("__unm")))
	assert.Equal(t, BoolValue(true), results.Get(StringValue("__bnot")))
}

func TestConcatChargesCPUAndAvoidsToStringOnMetamethod(t *testing.T) {
	r := New(io.Discard)
	mt := r.MainThread()

	// Concat on large strings charges CPU proportional to combined length.
	r.PushContext(RuntimeContextDef{HardLimits: RuntimeResources{Cpu: 100000, Memory: 1 << 20}})
	s1 := StringValue(strings.Repeat("a", 2048))
	s2 := StringValue(strings.Repeat("b", 2048))
	cpuBefore := r.UsedResources().Cpu
	res, err := Concat(mt, s1, s2)
	cpuAfter := r.UsedResources().Cpu
	r.PopContext()
	require.NoError(t, err)
	assert.Len(t, res.AsString(), 4096)
	assert.GreaterOrEqual(t, cpuAfter-cpuBefore, uint64(64))

	// Concat on table with __concat invokes metamethod directly.
	meta := r.NewTable()
	r.SetEnvGoFunc(meta, "__concat", func(_ *Thread, c *GoCont) (Cont, error) {
		return c.PushingNext1(r, StringValue("custom_concat")), nil
	}, 2, false)
	tbl := r.NewTable()
	tbl.SetMetatable(meta)
	got, err := Concat(mt, TableValue(tbl), StringValue("x"))
	require.NoError(t, err)
	assert.Equal(t, StringValue("custom_concat"), got)
}

func TestMetatableHandlesNonComparableLightUserData(t *testing.T) {
	r := New(io.Discard)
	tbl := r.NewTable()
	meta := r.NewTable()
	nonComparable := LightUserDataValue(LightUserData{Data: []int{1, 2, 3}})
	r.SetTable(meta, metaNames[metaMetatable], nonComparable)
	tbl.SetMetatable(meta)

	got := r.Metatable(TableValue(tbl))
	assert.False(t, got.IsNil())
	_, ok := got.iface.(LightUserData)
	assert.True(t, ok)
}

func TestLinearUnusedAndLinearRequireOverflowSaturation(t *testing.T) {
	var manager runtimeContextManager
	manager.ResetRoot(RuntimeResources{Cpu: math.MaxUint64, Memory: 0}, 0)
	// UnusedCPU * 4 overflows uint64 and must saturate to MaxUint64, not wrap to 0.
	assert.Equal(t, uint64(math.MaxUint64), manager.LinearUnused(4))

	// LinearRequire with huge amt must saturate and trigger memory limit rather than wrapping.
	r := New(io.Discard)
	_, err := r.MainThread().CallContext(RuntimeContextDef{
		HardLimits: RuntimeResources{Memory: 1000},
	}, func() error {
		r.RequireMem(500)
		r.LinearRequire(4, math.MaxUint64)
		return nil
	})
	require.Error(t, err)
	var termErr ContextTerminationError
	require.ErrorAs(t, err, &termErr)
	assert.Equal(t, TerminationMemoryLimit, termErr.Kind())
}

func TestSlotCacheIndexMissAndFunctionMetamethod(t *testing.T) {
	r := New(io.Discard)
	mt := r.MainThread()

	// Table with metatable lacking __index: missing field returns nil and caches metaAbsent.
	meta := r.NewTable()
	r.SetTable(meta, StringValue("other"), IntValue(1))
	tbl := r.NewTable()
	tbl.SetMetatable(meta)
	var hint lookupHint

	val, err := indexStringAt(mt, TableValue(tbl), StringValue("missing"), &hint)
	require.NoError(t, err)
	assert.True(t, val.IsNil())
	assert.NotZero(t, meta.metaAbsent&(1<<metaIndex))

	// Adding __index to metatable invalidates metaAbsent and invokes function __index.
	calls := 0
	r.SetEnvGoFunc(meta, "__index", func(_ *Thread, c *GoCont) (Cont, error) {
		calls++
		return c.PushingNext1(r, StringValue("from_fn:"+c.Arg(1).AsString())), nil
	}, 2, false)
	val2, err := indexStringAt(mt, TableValue(tbl), StringValue("hello"), &hint)
	require.NoError(t, err)
	assert.Equal(t, StringValue("from_fn:hello"), val2)
	assert.Equal(t, 1, calls)

	// Indexing non-table without __index still returns index error.
	_, err = indexStringAt(mt, IntValue(5), StringValue("field"), &hint)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "attempt to index a number value")
}

func TestRecursiveLiveVarargsRemainChargedAcrossNonTailCalls(t *testing.T) {
	r := New(io.Discard)
	mt := r.MainThread()
	env := r.GlobalEnv()

	chunk, err := r.CompileAndLoadLuaChunk("recursive_varargs", []byte(`
		local function f(n, ...)
			if n == 0 then
				return (...)
			end
			local v = f(n - 1, ...)
			return v + (...)
		end
		return f(...)
	`), TableValue(env))
	require.NoError(t, err)

	// Build 1024 arguments plus recursion depth 5 => 6 simultaneous live buffers.
	// A memory limit sized for ~3 buffers must reject the recursion instead of
	// releasing suspended callers' live vararg buffers early.
	const argCount = 1024
	args := make([]Value, 1+argCount)
	args[0] = IntValue(5)
	for i := 1; i <= argCount; i++ {
		args[i] = IntValue(1)
	}
	threeBuffers := uint64(3 * argCount * 24)
	_, err = mt.CallContext(RuntimeContextDef{
		HardLimits: RuntimeResources{Cpu: 500000, Memory: threeBuffers},
	}, func() error {
		term := NewTerminationWith(nil, 1, false)
		return Call(mt, FunctionValue(chunk), args, term)
	})
	require.Error(t, err)
	var termErr ContextTerminationError
	require.ErrorAs(t, err, &termErr)
	assert.Equal(t, TerminationMemoryLimit, termErr.Kind())
}

func TestNestedPanicPreservesQuotaUsageInParentContext(t *testing.T) {
	r := New(io.Discard)
	mt := r.MainThread()

	_, err := mt.CallContext(RuntimeContextDef{
		HardLimits: RuntimeResources{Cpu: 100},
	}, func() error {
		func() {
			defer func() {
				rec := recover()
				assert.Equal(t, "ordinary panic", rec)
			}()
			_, _ = mt.CallContext(RuntimeContextDef{
				HardLimits: RuntimeResources{Cpu: 100},
			}, func() error {
				mt.RequireCPU(60)
				panic("ordinary panic")
			})
		}()
		// Parent must already reflect the 60 CPU units consumed before the panic,
		// so charging another 60 units must hit the parent's 100-unit limit.
		assert.Equal(t, uint64(60), mt.UsedResources().Cpu)
		mt.RequireCPU(60)
		return nil
	})
	require.Error(t, err)
	var termErr ContextTerminationError
	require.ErrorAs(t, err, &termErr)
	assert.Equal(t, TerminationCPULimit, termErr.Kind())

	// If child exhausts the inherited limit and a deferred cleanup replaces the panic
	// with an ordinary value, PopContext must still enforce the parent's hard limit
	// so the parent cannot recover and return success.
	_, err2 := mt.CallContext(RuntimeContextDef{
		HardLimits: RuntimeResources{Cpu: 100},
	}, func() error {
		func() {
			defer func() {
				_ = recover()
			}()
			_, _ = mt.CallContext(RuntimeContextDef{
				HardLimits: RuntimeResources{Cpu: 100},
			}, func() error {
				defer func() {
					panic("cleanup panic")
				}()
				mt.RequireCPU(100)
				return nil
			})
		}()
		return nil
	})
	require.Error(t, err2)
	var termErr2 ContextTerminationError
	require.ErrorAs(t, err2, &termErr2)
	assert.Equal(t, TerminationCPULimit, termErr2.Kind())
}

func TestBoxValueZeroAllocInInterface(t *testing.T) {
	cell := newCellWithID(1, IntValue(42))
	var sink Value
	allocs := testing.AllocsPerRun(100, func() {
		sink = BoxValue(cell)
	})
	assert.Zero(t, allocs)
	assert.Equal(t, IntValue(42), sink.iface.(Cell).get())
}
