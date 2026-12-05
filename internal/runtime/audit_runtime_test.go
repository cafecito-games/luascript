package runtime

import (
	"fmt"
	"io"
	"math"
	"strings"
	"sync"
	"testing"
	"unsafe"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/internal/code"
)

func installBaseTestHelpers(r *Runtime) {
	env := r.GlobalEnv()
	SolemnlyDeclareCompliance(
		ComplyCpuSafe|ComplyMemSafe,
		r.SetEnvGoFunc(env, "pcall", func(t *Thread, c *GoCont) (Cont, error) {
			return t.ProtectedCall("pcall", c.Arg(0), c.Etc(), nil, c.Next()), nil
		}, 1, true),
		r.SetEnvGoFunc(env, "xpcall", func(t *Thread, c *GoCont) (Cont, error) {
			handler, err := c.CallableArg(1)
			if err != nil {
				return nil, err
			}
			return t.ProtectedCall("xpcall", c.Arg(0), c.Etc(), handler, c.Next()), nil
		}, 2, true),
		r.SetEnvGoFunc(env, "error", func(t *Thread, c *GoCont) (Cont, error) {
			msg := NilValue
			level := int64(1)
			if c.NArgs() >= 1 {
				msg = c.Arg(0)
			}
			if c.NArgs() >= 2 && !c.Arg(1).IsNil() {
				var err error
				level, err = c.IntArg(1)
				if err != nil {
					return nil, err
				}
			}
			rtErr := NewError(msg)
			if level <= 0 {
				rtErr = rtErr.AddContext(c.Next(), 0)
			} else {
				rtErr = rtErr.AddContext(c.Next(), ClampToInt(level))
			}
			return nil, rtErr
		}, 2, false, NoYieldAcross),
		r.SetEnvGoFunc(env, "setmetatable", func(t *Thread, c *GoCont) (Cont, error) {
			tbl, err := c.TableArg(0)
			if err != nil {
				return nil, err
			}
			if c.Arg(1).IsNil() {
				tbl.SetMetatable(nil)
			} else {
				meta, err := c.TableArg(1)
				if err != nil {
					return nil, err
				}
				tbl.SetMetatable(meta)
			}
			return c.PushingNext1(t.Runtime, TableValue(tbl)), nil
		}, 2, false, NoYieldAcross),
		r.SetEnvGoFunc(env, "tostring", func(t *Thread, c *GoCont) (Cont, error) {
			s, _ := c.Arg(0).ToString()
			return c.PushingNext1(t.Runtime, StringValue(s)), nil
		}, 1, false, NoYieldAcross),
	)
}

func TestCyclicAndNonStringMetatableNameDoesNotOverflow(t *testing.T) {
	r := New(io.Discard)
	tbl := r.NewTable()
	meta := r.NewTable()
	r.SetTable(meta, StringValue("__name"), TableValue(tbl))
	tbl.SetMetatable(meta)

	val := TableValue(tbl)
	assert.Equal(t, "table", val.CustomTypeName())
	formatted, ok := val.ToString()
	assert.False(t, ok)
	assert.True(t, strings.HasPrefix(formatted, "table: 0x"), "got %q", formatted)

	// Non-string __name values (such as numbers) must also be ignored per Lua 5.5.
	r.SetTable(meta, StringValue("__name"), IntValue(42))
	assert.Equal(t, "table", val.CustomTypeName())
	formatted, _ = val.ToString()
	assert.True(t, strings.HasPrefix(formatted, "table: 0x"), "got %q", formatted)

	// String __name continues to work.
	r.SetTable(meta, StringValue("__name"), StringValue("custom"))
	assert.Equal(t, "custom", val.CustomTypeName())
	formatted, _ = val.ToString()
	assert.True(t, strings.HasPrefix(formatted, "custom: 0x"), "got %q", formatted)

	// Cyclic __name on userdata must not overflow either.
	ud := NewUserData(struct{}{}, nil)
	udMeta := r.NewTable()
	r.SetTable(udMeta, StringValue("__name"), UserDataValue(ud))
	ud.SetMetatable(udMeta)
	assert.Equal(t, "userdata", UserDataValue(ud).CustomTypeName())
	udStr, _ := UserDataValue(ud).ToString()
	assert.True(t, strings.HasPrefix(udStr, "userdata: 0x"), "got %q", udStr)

	// Raising a cyclic-__name table as an error must format cleanly.
	r.SetTable(meta, StringValue("__name"), TableValue(tbl))
	assert.Contains(t, NewError(val).Error(), "table: 0x")
}

func TestPcallUnwindReleasesLuaAndGoContinuations(t *testing.T) {
	r := New(io.Discard)
	installBaseTestHelpers(r)
	mt := r.MainThread()
	env := r.GlobalEnv()

	// Reusing a closure across 500 failing pcalls must succeed well within a 16 KiB limit.
	reusedChunk, err := r.CompileAndLoadLuaChunk("pcall_unwind", []byte(`
		local function deep(n)
			if n == 0 then
				error("x")
			end
			return deep(n - 1)
		end
		local failures = 0
		for i = 1, 500 do
			local ok = pcall(deep, 3)
			if not ok then
				failures = failures + 1
			end
		end
		return failures
	`), TableValue(env))
	require.NoError(t, err)

	ctx, err := mt.CallContext(RuntimeContextDef{
		HardLimits: RuntimeResources{Cpu: 500_000, Memory: 16 * 1024},
	}, func() error {
		term := NewTerminationWith(nil, 1, false)
		if callErr := Call(mt, FunctionValue(reusedChunk), nil, term); callErr != nil {
			return callErr
		}
		assert.Equal(t, IntValue(500), term.Get(0))
		return nil
	})
	require.NoError(t, err)
	assert.Less(t, ctx.UsedResources().Memory, uint64(16*1024))

	// Erroring with a non-string value (no error-string allocation) across 500 pcalls must keep
	// net memory constant at just the single closure size (zero frame leak).
	zeroAllocErrChunk, err := r.CompileAndLoadLuaChunk("pcall_zero_leak", []byte(`
		local function fail() error(123) end
		for i = 1, 500 do
			pcall(fail)
		end
	`), TableValue(env))
	require.NoError(t, err)

	ctx2, err := mt.CallContext(RuntimeContextDef{
		HardLimits: RuntimeResources{Cpu: 500_000, Memory: 4 * 1024},
	}, func() error {
		return Call(mt, FunctionValue(zeroAllocErrChunk), nil, NewTerminationWith(nil, 0, false))
	})
	require.NoError(t, err)
	wantClosureMem := uint64(unsafe.Sizeof(Closure{}) + unsafe.Sizeof(Cell{}))
	assert.Equal(t, wantClosureMem, ctx2.UsedResources().Memory)

	// Fresh closure per iteration: only closures + error strings remain charged (no frame leak).
	freshClosureChunk, err := r.CompileAndLoadLuaChunk("pcall_fresh_closures", []byte(`
		for i = 1, 500 do
			pcall(function() error(123) end)
		end
	`), TableValue(env))
	require.NoError(t, err)

	ctx3, err := mt.CallContext(RuntimeContextDef{
		HardLimits: RuntimeResources{Cpu: 500_000, Memory: 64 * 1024},
	}, func() error {
		return Call(mt, FunctionValue(freshClosureChunk), nil, NewTerminationWith(nil, 0, false))
	})
	require.NoError(t, err)
	assert.Equal(t, 500*wantClosureMem, ctx3.UsedResources().Memory)

	// xpcall message handler must still observe the live stack before frames are unwound,
	// and frames must be released once xpcall finishes (including when the handler errors).
	var observedStack string
	SolemnlyDeclareCompliance(
		ComplyCpuSafe|ComplyMemSafe,
		r.SetEnvGoFunc(env, "capture_trace", func(t *Thread, c *GoCont) (Cont, error) {
			observedStack = t.Traceback("", c.Next())
			return c.PushingNext1(t.Runtime, c.Arg(0)), nil
		}, 1, false, NoYieldAcross),
	)

	xpcallChunk, err := r.CompileAndLoadLuaChunk("xpcall_unwind", []byte(`
		local function boom() error(99) end
		local captured = false
		local function handler(e)
			if not captured then
				captured = true
				return capture_trace(e)
			end
			return e
		end
		local function badHandler(e) error(e) end
		for i = 1, 200 do
			local ok, val = xpcall(boom, handler)
			if ok or val ~= 99 then
				error("unexpected xpcall result")
			end
		end
		local ok2, msg2 = xpcall(boom, badHandler)
		return ok2, msg2
	`), TableValue(env))
	require.NoError(t, err)

	ctx4, err := mt.CallContext(RuntimeContextDef{
		HardLimits: RuntimeResources{Cpu: 500_000, Memory: 8 * 1024},
	}, func() error {
		term := NewTerminationWith(nil, 2, false)
		if callErr := Call(mt, FunctionValue(xpcallChunk), nil, term); callErr != nil {
			return callErr
		}
		assert.Equal(t, BoolValue(false), term.Get(0))
		assert.Equal(t, StringValue("error in error handling"), term.Get(1))
		return nil
	})
	require.NoError(t, err)
	assert.Contains(t, observedStack, "in function boom")
	assert.Less(t, ctx4.UsedResources().Memory, uint64(4*1024))

	// A Go callback that invokes Call(..., c.Next()) and propagates the returned error
	// must not have its suspended Lua caller recycled before the outer loop unwinds.
	failingFn, err := r.CompileAndLoadLuaChunk("nested_fail", []byte(`error("nested_boom")`), TableValue(env))
	require.NoError(t, err)
	SolemnlyDeclareCompliance(
		ComplyCpuSafe|ComplyMemSafe,
		r.SetEnvGoFunc(env, "host_nested_call", func(t *Thread, c *GoCont) (Cont, error) {
			return nil, Call(t, FunctionValue(failingFn), nil, c.Next())
		}, 0, false, NoYieldAcross),
	)
	callerChunk, err := r.CompileAndLoadLuaChunk("nested_caller", []byte(`
		local n = host_nested_call()
		return n + 1
	`), TableValue(env))
	require.NoError(t, err)
	nestedErr := Call(mt, FunctionValue(callerChunk), nil, NewTerminationWith(nil, 1, false))
	require.Error(t, nestedErr)
	assert.Contains(t, nestedErr.Error(), "nested_boom")

	// A failing native __close handler (e.g. __close = error) during protectedCall.caught
	// must return false and the close error cleanly without panicking on unwound frames.
	closeErrChunk, err := r.CompileAndLoadLuaChunk("pcall_close_error", []byte(`
		local function run(x)
			local c <close> = setmetatable({}, { __close = error })
			return x + 1
		end
		return pcall(run, nil)
	`), TableValue(env))
	require.NoError(t, err)
	closeTerm := NewTerminationWith(nil, 2, false)
	require.NoError(t, Call(mt, FunctionValue(closeErrChunk), nil, closeTerm))
	assert.Equal(t, BoolValue(false), closeTerm.Get(0))
	assert.Contains(t, closeTerm.Get(1).AsString(), "#2 must be an integer")

	// Verify custom Cont wrapper passed as nested Call result continuation stops unwinding.
	wrapperErr := r.NewGoFunction(func(_ *Thread, _ *GoCont) (Cont, error) {
		return nil, NewError(StringValue("wrapped_boom"))
	}, "wrapped_fail", 0, false, NoYieldAcross)
	SolemnlyDeclareCompliance(
		ComplyCpuSafe|ComplyMemSafe,
		wrapperErr,
		r.SetEnvGoFunc(env, "host_wrapped_call", func(t *Thread, c *GoCont) (Cont, error) {
			w := &customContWrapper{next: c.Next()}
			if callErr := Call(t, FunctionValue(wrapperErr), nil, w); callErr != nil {
				return c.PushingNext1(t.Runtime, IntValue(42)), nil
			}
			return c.Next(), nil
		}, 0, false, NoYieldAcross),
	)
	wrapCallerChunk, err := r.CompileAndLoadLuaChunk("wrapped_caller", []byte(`
		local n = host_wrapped_call()
		return n + 1
	`), TableValue(env))
	require.NoError(t, err)
	wrapTerm := NewTerminationWith(nil, 1, false)
	require.NoError(t, Call(mt, FunctionValue(wrapCallerChunk), nil, wrapTerm))
	assert.Equal(t, IntValue(43), wrapTerm.Get(0))
}

type customContWrapper struct {
	next Cont
}

func (w *customContWrapper) Next() Cont                        { return w.next }
func (w *customContWrapper) Parent() Cont                      { return w.next }
func (w *customContWrapper) DebugInfo() *DebugInfo             { return nil }
func (w *customContWrapper) Push(*Runtime, Value)              {}
func (w *customContWrapper) PushEtc(*Runtime, []Value)         {}
func (w *customContWrapper) RunInThread(*Thread) (Cont, error) { return w.next, nil }

func TestPushEtcShortCircuitsAndMetersVarargs(t *testing.T) {
	r := New(io.Discard)
	mt := r.MainThread()
	env := r.GlobalEnv()

	// Passing 2000 varargs to a 0-arg function must short-circuit in O(1) without looping.
	zeroArgChunk, err := r.CompileAndLoadLuaChunk("zero_arg_varargs", []byte(`
		local function noop() end
		local function dispatch(...)
			for i = 1, 500 do
				noop(...)
			end
		end
		return dispatch
	`), TableValue(env))
	require.NoError(t, err)

	term := NewTerminationWith(nil, 1, false)
	require.NoError(t, Call(mt, FunctionValue(zeroArgChunk), nil, term))
	dispatchFn := term.Get(0)

	args := make([]Value, 2000)
	for i := range args {
		args[i] = IntValue(int64(i))
	}

	ctx, err := mt.CallContext(RuntimeContextDef{
		HardLimits: RuntimeResources{Cpu: 50_000, Memory: 256 * 1024},
	}, func() error {
		return Call(mt, dispatchFn, args, NewTerminationWith(nil, 0, false))
	})
	require.NoError(t, err)
	// Without short-circuiting, 500 * 2000 = 1,000,000 loop iterations would run; CPU stays tiny.
	assert.Less(t, ctx.UsedResources().Cpu, uint64(25_000))

	// Passing many varargs to a vararg Lua function must charge CPU in bulk and trip CPU limit.
	varargChunk, err := r.CompileAndLoadLuaChunk("vararg_lua", []byte(`
		local function take(...) end
		local function dispatch(...)
			for i = 1, 20 do
				take(...)
			end
		end
		return dispatch
	`), TableValue(env))
	require.NoError(t, err)

	term2 := NewTerminationWith(nil, 1, false)
	require.NoError(t, Call(mt, FunctionValue(varargChunk), nil, term2))
	_, err = mt.CallContext(RuntimeContextDef{
		HardLimits: RuntimeResources{Cpu: 5_000},
	}, func() error {
		return Call(mt, term2.Get(0), args, NewTerminationWith(nil, 0, false))
	})
	var termErr ContextTerminationError
	require.ErrorAs(t, err, &termErr)
	assert.Equal(t, TerminationCPULimit, termErr.Kind())

	// Passing many varargs to a vararg Go function must also charge CPU when Memory limit is 0.
	SolemnlyDeclareCompliance(
		ComplyCpuSafe|ComplyMemSafe,
		r.SetEnvGoFunc(env, "go_vararg", func(t *Thread, c *GoCont) (Cont, error) {
			return c.Next(), nil
		}, 0, true, NoYieldAcross),
	)
	goVarargChunk, err := r.CompileAndLoadLuaChunk("vararg_go", []byte(`
		local function dispatch(...)
			for i = 1, 20 do
				go_vararg(...)
			end
		end
		return dispatch
	`), TableValue(env))
	require.NoError(t, err)

	term3 := NewTerminationWith(nil, 1, false)
	require.NoError(t, Call(mt, FunctionValue(goVarargChunk), nil, term3))
	_, err = mt.CallContext(RuntimeContextDef{
		HardLimits: RuntimeResources{Cpu: 5_000},
	}, func() error {
		return Call(mt, term3.Get(0), args, NewTerminationWith(nil, 0, false))
	})
	require.ErrorAs(t, err, &termErr)
	assert.Equal(t, TerminationCPULimit, termErr.Kind())
}

func TestRecoveredQuotaPanicRemainsKilled(t *testing.T) {
	r := New(io.Discard)
	mt := r.MainThread()
	env := r.GlobalEnv()

	SolemnlyDeclareCompliance(
		ComplyCpuSafe|ComplyMemSafe,
		r.SetEnvGoFunc(env, "swallow_quota_cpu", func(t *Thread, c *GoCont) (Cont, error) {
			func() {
				defer func() { _ = recover() }()
				t.RequireCPU(1000)
			}()
			return c.Next(), nil
		}, 0, false, NoYieldAcross),
		r.SetEnvGoFunc(env, "swallow_quota_mem", func(t *Thread, c *GoCont) (Cont, error) {
			func() {
				defer func() { _ = recover() }()
				t.RequireMem(4096)
			}()
			// Even if memory is subsequently released, the killed context must still panic.
			t.ReleaseMem(4096)
			return c.Next(), nil
		}, 0, false, NoYieldAcross),
	)

	cpuChunk, err := r.CompileAndLoadLuaChunk("recover_cpu", []byte(`
		swallow_quota_cpu()
		local x = 0
		for i = 1, 100 do x = x + i end
		return x
	`), TableValue(env))
	require.NoError(t, err)

	_, err = mt.CallContext(RuntimeContextDef{
		HardLimits: RuntimeResources{Cpu: 100},
	}, func() error {
		return Call(mt, FunctionValue(cpuChunk), nil, NewTerminationWith(nil, 1, false))
	})
	var termErr ContextTerminationError
	require.ErrorAs(t, err, &termErr)
	assert.Equal(t, TerminationCPULimit, termErr.Kind())

	memChunk, err := r.CompileAndLoadLuaChunk("recover_mem", []byte(`
		swallow_quota_mem()
		local t = {}
		return t
	`), TableValue(env))
	require.NoError(t, err)

	_, err = mt.CallContext(RuntimeContextDef{
		HardLimits: RuntimeResources{Memory: 2048},
	}, func() error {
		return Call(mt, FunctionValue(memChunk), nil, NewTerminationWith(nil, 1, false))
	})
	require.ErrorAs(t, err, &termErr)
	assert.Equal(t, TerminationMemoryLimit, termErr.Kind())

	// Even an allocation-free infinite loop after a recovered memory panic in a
	// memory-only context must terminate immediately on the next opcode.
	memLoopChunk, err := r.CompileAndLoadLuaChunk("recover_mem_loop", []byte(`
		swallow_quota_mem()
		local x = 0
		while true do
			x = x + 1
		end
	`), TableValue(env))
	require.NoError(t, err)

	_, err = mt.CallContext(RuntimeContextDef{
		HardLimits: RuntimeResources{Memory: 2048},
	}, func() error {
		return Call(mt, FunctionValue(memLoopChunk), nil, NewTerminationWith(nil, 1, false))
	})
	require.ErrorAs(t, err, &termErr)
	assert.Equal(t, TerminationMemoryLimit, termErr.Kind())
}

func TestPushContextPreservesExceededSoftLimitDue(t *testing.T) {
	var manager runtimeContextManager
	manager.initRoot()

	// Parent has a soft CPU limit of 50 and exceeds it.
	manager.PushContext(RuntimeContextDef{
		SoftLimits: RuntimeResources{Cpu: 50},
	})
	manager.RequireCPU(50)
	assert.True(t, manager.Due(), "parent must be due at soft limit")

	// Pushing a child context without new limits must NOT clear Due().
	manager.PushContext(RuntimeContextDef{})
	assert.True(t, manager.Due(), "child must remain due when parent soft limit was reached")

	// Even a grandchild context with a larger soft limit must remain Due().
	manager.PushContext(RuntimeContextDef{
		SoftLimits: RuntimeResources{Cpu: 1000},
	})
	assert.True(t, manager.Due(), "grandchild must remain due when ancestor soft limit was reached")

	manager.PopContext()
	manager.PopContext()
	assert.True(t, manager.Due(), "parent must remain due after popping children")
	manager.PopContext()

	// Also verify strictly exceeded (used > softLimit) for memory.
	manager.PushContext(RuntimeContextDef{
		SoftLimits: RuntimeResources{Memory: 100},
	})
	manager.RequireMem(250)
	assert.True(t, manager.Due())
	manager.PushContext(RuntimeContextDef{})
	assert.True(t, manager.Due())
	manager.PopContext()
	manager.PopContext()
}

func TestCallRecursiveCallableMetamethod(t *testing.T) {
	r := New(io.Discard)
	installBaseTestHelpers(r)
	mt := r.MainThread()
	env := r.GlobalEnv()

	// Helper Go function that invokes its argument via runtime.Call.
	SolemnlyDeclareCompliance(
		ComplyCpuSafe|ComplyMemSafe,
		r.SetEnvGoFunc(env, "go_call", func(t *Thread, c *GoCont) (Cont, error) {
			res := NewTerminationWith(c, 1, false)
			if err := Call(t, c.Arg(0), c.Etc(), res); err != nil {
				return nil, err
			}
			return c.PushingNext1(t.Runtime, res.Get(0)), nil
		}, 1, true),
	)

	// Recursive callable table called 25 times (> maxCallChainLength = 15) through Call().
	chunk, err := r.CompileAndLoadLuaChunk("recursive_call", []byte(`
		local obj = {}
		setmetatable(obj, {
			__call = function(self, n)
				if n <= 0 then
					return 0
				end
				return 1 + go_call(self, n - 1)
			end
		})
		return go_call(obj, 25)
	`), TableValue(env))
	require.NoError(t, err)

	term := NewTerminationWith(nil, 1, false)
	require.NoError(t, Call(mt, FunctionValue(chunk), nil, term))
	assert.Equal(t, IntValue(25), term.Get(0))

	// Chained __call (a -> b -> fn) via Call() must pass (b, a, args...) in Lua 5.5 order.
	chainChunk, err := r.CompileAndLoadLuaChunk("chained_call", []byte(`
		local a, b = { name = "a" }, { name = "b" }
		setmetatable(b, {
			__call = function(selfB, selfA, x, y)
				return selfB.name .. ":" .. selfA.name .. ":" .. (x + y)
			end
		})
		setmetatable(a, { __call = b })
		return go_call(a, 10, 32)
	`), TableValue(env))
	require.NoError(t, err)

	term2 := NewTerminationWith(nil, 1, false)
	require.NoError(t, Call(mt, FunctionValue(chainChunk), nil, term2))
	assert.Equal(t, StringValue("b:a:42"), term2.Get(0))

	// Genuine __call cycle must still be rejected.
	cycleChunk, err := r.CompileAndLoadLuaChunk("cyclic_call", []byte(`
		local a = {}
		setmetatable(a, { __call = a })
		return go_call(a)
	`), TableValue(env))
	require.NoError(t, err)

	err = Call(mt, FunctionValue(cycleChunk), nil, NewTerminationWith(nil, 1, false))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "'__call' chain too long")
}

func TestMetamethodAndCloseSyncPCAndPreserveTraceback(t *testing.T) {
	r := New(io.Discard)
	installBaseTestHelpers(r)
	mt := r.MainThread()
	env := r.GlobalEnv()

	cases := []struct {
		name     string
		source   string
		wantLine string
	}{
		{
			name: "__add reports caller line",
			source: `local a = setmetatable({}, {
	__add = function()
		error("add_err", 2)
	end
})
local x = 1
local y = a + x
return y`,
			wantLine: "test_pc:7: add_err",
		},
		{
			name: "__index reports caller line",
			source: `local a = setmetatable({}, {
	__index = function()
		error("idx_err", 2)
	end
})
local dummy = 1
local v = a.missing
return v`,
			wantLine: "test_pc:7: idx_err",
		},
		{
			name: "__newindex reports caller line",
			source: `local a = setmetatable({}, {
	__newindex = function()
		error("newidx_err", 2)
	end
})
local dummy = 1
a.missing = 99`,
			wantLine: "test_pc:7: newidx_err",
		},
		{
			name: "__lt reports caller line",
			source: `local mt = {
	__lt = function()
		error("lt_err", 2)
	end
}
local a, b = setmetatable({}, mt), setmetatable({}, mt)
if a < b then return 1 end`,
			wantLine: "test_pc:7: lt_err",
		},
		{
			name: "__eq reports caller line",
			source: `local mt = {
	__eq = function()
		error("eq_err", 2)
	end
}
local a, b = setmetatable({}, mt), setmetatable({}, mt)
if a == b then return 1 end`,
			wantLine: "test_pc:7: eq_err",
		},
		{
			name: "__concat reports caller line",
			source: `local a = setmetatable({}, {
	__concat = function()
		error("concat_err", 2)
	end
})
local x = "hi"
local y = a .. x
return y`,
			wantLine: "test_pc:7: concat_err",
		},
		{
			name: "__len reports caller line",
			source: `local a = setmetatable({}, {
	__len = function()
		error("len_err", 2)
	end
})
local dummy = 1
local n = #a
return n`,
			wantLine: "test_pc:7: len_err",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			chunk, err := r.CompileAndLoadLuaChunk("test_pc", []byte(tc.source), TableValue(env))
			require.NoError(t, err)
			err = Call(mt, FunctionValue(chunk), nil, NewTerminationWith(nil, 1, false))
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantLine)
		})
	}

	// OpClStack must sync c.pc before calling __close instead of leaving a stale earlier call PC.
	t.Run("__close does not report stale earlier call line", func(t *testing.T) {
		unit, _, err := r.CompileLuaChunk("test_close_pc", []byte(`local function make()
	return setmetatable({}, {
		__close = function()
			error("close_err", 2)
		end
	})
end
do
	local c <close> = make()
	local x = 1
end
return 0`))
		require.NoError(t, err)
		// Attach an explicit line number to OpClStack (which IR emits without a line)
		// so we verify c.pc points directly to the OpClStack instruction during __close.
		for i, op := range unit.Code {
			if !op.HasType1() && op.TypePfx() == code.Type5Pfx && op.GetJ() == code.OpClStack && !op.GetF() {
				unit.Lines[i] = 11
			}
		}
		clos := r.LoadLuaUnit(unit, TableValue(env))
		err = Call(mt, FunctionValue(clos), nil, NewTerminationWith(nil, 1, false))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "test_close_pc:11: close_err")
	})

	// Uncaught error inside a nested function called from a metamethod must retain inner frames.
	tbChunk, err := r.CompileAndLoadLuaChunk("tb_meta", []byte(`
		local function innerFail()
			error("inner_boom")
		end
		local function addMeta()
			innerFail()
		end
		local function outerCaller(a)
			return a + 1
		end
		local t = setmetatable({}, { __add = addMeta })
		return outerCaller(t)
	`), TableValue(env))
	require.NoError(t, err)

	err = Call(mt, FunctionValue(tbChunk), nil, NewTerminationWith(nil, 1, false))
	require.Error(t, err)
	rtErr, ok := AsError(err)
	require.True(t, ok)
	tb := rtErr.Traceback()
	assert.Contains(t, tb, "innerFail")
	assert.Contains(t, tb, "addMeta")
	assert.Contains(t, tb, "outerCaller")
}

func TestHashCollisionProbesAndTableGrowthQuotas(t *testing.T) {
	r := New(io.Discard)
	mt := r.MainThread()

	// Build a table with > smallHashTableSize slots containing keys colliding in the same bucket.
	tbl := r.NewTable()
	const mask = 63
	var colliding []Value
	for i := int64(1); len(colliding) < 25; i++ {
		k := StringValue(fmt.Sprintf("k_%d", i))
		if k.Hash()&mask == 7 {
			colliding = append(colliding, k)
		}
	}
	// Populate enough distinct entries so table grows to 64 slots.
	for i := range 35 {
		r.SetTable(tbl, StringValue(fmt.Sprintf("pad_%d", i)), IntValue(int64(i)))
	}
	for i, k := range colliding {
		r.SetTable(tbl, k, IntValue(int64(i+1)))
	}

	// Measure CPU for looking up the key deepest in the collision chain.
	deepKey := colliding[0]
	var maxCPU uint64
	for _, k := range colliding {
		ctx, err := mt.CallContext(RuntimeContextDef{
			HardLimits: RuntimeResources{Cpu: 1000},
		}, func() error {
			val, idxErr := Index(mt, TableValue(tbl), k)
			require.NoError(t, idxErr)
			require.False(t, val.IsNil())
			return nil
		})
		require.NoError(t, err)
		if ctx.UsedResources().Cpu > maxCPU {
			maxCPU = ctx.UsedResources().Cpu
			deepKey = k
		}
	}
	assert.Greater(t, maxCPU, uint64(10), "deep collision probe for %v must charge extra CPU", deepKey)

	// Table growth must check memory budget BEFORE allocating the larger backing slice.
	growTbl := r.NewTable()
	for i := int64(1); i <= 8; i++ {
		r.SetTable(growTbl, IntValue(i), IntValue(i))
	}
	require.NotNil(t, growTbl.array)
	origLen := len(growTbl.values)
	nextGrowthBytes := uint64(2*origLen) * uint64(unsafe.Sizeof(Value{}))

	_, err := mt.CallContext(RuntimeContextDef{
		HardLimits: RuntimeResources{Memory: nextGrowthBytes - 1},
	}, func() error {
		r.SetTable(growTbl, IntValue(int64(origLen+1)), IntValue(999))
		return nil
	})
	var termErr ContextTerminationError
	require.ErrorAs(t, err, &termErr)
	assert.Equal(t, TerminationMemoryLimit, termErr.Kind())
	assert.Len(t, growTbl.values, origLen, "array backing slice must not grow when over memory limit")
}

func TestClosureCloseStackCompilePrepForAndErrorQuotas(t *testing.T) {
	t.Run("NewClosure charges Closure struct size", func(t *testing.T) {
		r := New(io.Discard)
		c := &Code{code: []code.Opcode{code.Call(r0)}, RegCount: 1}
		_, err := r.MainThread().CallContext(RuntimeContextDef{
			HardLimits: RuntimeResources{Memory: uint64(unsafe.Sizeof(Closure{})) - 1},
		}, func() error {
			_ = NewClosure(r, c)
			return nil
		})
		var termErr ContextTerminationError
		require.ErrorAs(t, err, &termErr)
		assert.Equal(t, TerminationMemoryLimit, termErr.Kind())
	})

	t.Run("closeStack charges memory and ResetThread drops oversized backing slice", func(t *testing.T) {
		r := New(io.Discard)
		mt := r.MainThread()

		_, err := mt.CallContext(RuntimeContextDef{
			HardLimits: RuntimeResources{Memory: uint64(unsafe.Sizeof(Value{})) * 5},
		}, func() error {
			for range 10 {
				if pushErr := mt.pushToBeClosed(NilValue); pushErr != nil {
					return pushErr
				}
			}
			return nil
		})
		var termErr ContextTerminationError
		require.ErrorAs(t, err, &termErr)
		assert.Equal(t, TerminationMemoryLimit, termErr.Kind())
		assert.Equal(t, 0, mt.size())

		for range 200 {
			require.NoError(t, mt.pushToBeClosed(NilValue))
		}
		assert.Greater(t, cap(mt.stack), maxRetainedCloseStackCap)
		r.ResetThread()
		assert.Equal(t, 0, mt.size())
		assert.Nil(t, mt.stack)

		// Direct Call + ResetThread under a root memory limit must release discarded close-stack entries.
		r2 := New(io.Discard)
		mt2 := r2.MainThread()
		env2 := r2.GlobalEnv()
		SolemnlyDeclareCompliance(
			ComplyCpuSafe|ComplyMemSafe,
			r2.SetEnvGoFunc(env2, "fail", func(_ *Thread, _ *GoCont) (Cont, error) {
				return nil, NewError(IntValue(1))
			}, 0, false, NoYieldAcross),
		)
		closeErrChunk, compileErr := r2.CompileAndLoadLuaChunk("close_reset", []byte(`
			local x <close> = false
			fail()
		`), TableValue(env2))
		require.NoError(t, compileErr)
		r2.ResetRoot(RuntimeResources{Memory: 4096}, ComplyMemSafe)
		for range 300 {
			callErr := Call(mt2, FunctionValue(closeErrChunk), nil, NewTerminationWith(nil, 0, false))
			require.Error(t, callErr)
			r2.ResetThread()
		}
		assert.Equal(t, uint64(0), r2.UsedResources().Memory)
	})

	t.Run("compileLuaStat releases unitSize on IR error", func(t *testing.T) {
		r := New(io.Discard)
		// Construct a Lua function with > 255 live locals to trigger ErrNotEnoughRegisters in compileIR.
		var sb strings.Builder
		for i := range 270 {
			fmt.Fprintf(&sb, "local v%d = %d\n", i, i)
		}
		sb.WriteString("return v0")
		for i := 1; i < 270; i++ {
			fmt.Fprintf(&sb, " + v%d", i)
		}
		src := []byte(sb.String())

		ctx, err := r.MainThread().CallContext(RuntimeContextDef{
			HardLimits: RuntimeResources{Cpu: 1_000_000, Memory: 1 << 20},
		}, func() error {
			_, compileErr := r.CompileAndLoadLuaChunk("too_many_regs", src, TableValue(r.GlobalEnv()))
			return compileErr
		})
		require.Error(t, err)
		assert.Equal(t, uint64(0), ctx.UsedResources().Memory, "unitSize must be released on IR error")
	})

	t.Run("OpPrepFor charges CPU for long string to number conversion", func(t *testing.T) {
		r := New(io.Discard)
		mt := r.MainThread()
		env := r.GlobalEnv()
		r.SetTable(env, StringValue("huge"), StringValue(strings.Repeat(" ", 100_000)+"1"))

		chunk, err := r.CompileAndLoadLuaChunk("prep_for_str", []byte(`
			for i = huge, 1, 1 do end
		`), TableValue(env))
		require.NoError(t, err)

		_, err = mt.CallContext(RuntimeContextDef{
			HardLimits: RuntimeResources{Cpu: 500},
		}, func() error {
			return Call(mt, FunctionValue(chunk), nil, NewTerminationWith(nil, 0, false))
		})
		var termErr ContextTerminationError
		require.ErrorAs(t, err, &termErr)
		assert.Equal(t, TerminationCPULimit, termErr.Kind())
	})

	t.Run("Error.AddContext charges CPU for walk and memory for formatting", func(t *testing.T) {
		r := New(io.Discard)
		installBaseTestHelpers(r)
		mt := r.MainThread()
		env := r.GlobalEnv()

		bigMsg := strings.Repeat("A", 16*1024)
		r.SetTable(env, StringValue("bigMsg"), StringValue(bigMsg))

		chunk, err := r.CompileAndLoadLuaChunk("err_big_msg", []byte(`
			pcall(function() error(bigMsg) end)
		`), TableValue(env))
		require.NoError(t, err)

		_, err = mt.CallContext(RuntimeContextDef{
			HardLimits: RuntimeResources{Cpu: 100_000, Memory: 4 * 1024},
		}, func() error {
			return Call(mt, FunctionValue(chunk), nil, NewTerminationWith(nil, 0, false))
		})
		var termErr ContextTerminationError
		require.ErrorAs(t, err, &termErr)
		assert.Equal(t, TerminationMemoryLimit, termErr.Kind())

		// Deep non-tail stack walk in AddContext must charge CPU per frame walked.
		walkChunk, err := r.CompileAndLoadLuaChunk("err_walk", []byte(`
			local function dive(n)
				if n == 0 then
					error("x", 1000)
				end
				local res = dive(n - 1)
				return res
			end
			return pcall(dive, 40)
		`), TableValue(env))
		require.NoError(t, err)

		ctxWalk, err := mt.CallContext(RuntimeContextDef{
			HardLimits: RuntimeResources{Cpu: 100_000, Memory: 1 << 20},
		}, func() error {
			return Call(mt, FunctionValue(walkChunk), nil, NewTerminationWith(nil, 2, false))
		})
		require.NoError(t, err)

		noWalkChunk, err := r.CompileAndLoadLuaChunk("err_nowalk", []byte(`
			local function dive(n)
				if n == 0 then
					error("x", 1)
				end
				local res = dive(n - 1)
				return res
			end
			return pcall(dive, 40)
		`), TableValue(env))
		require.NoError(t, err)

		ctxNoWalk, err := mt.CallContext(RuntimeContextDef{
			HardLimits: RuntimeResources{Cpu: 100_000, Memory: 1 << 20},
		}, func() error {
			return Call(mt, FunctionValue(noWalkChunk), nil, NewTerminationWith(nil, 2, false))
		})
		require.NoError(t, err)
		assert.Greater(t, ctxWalk.UsedResources().Cpu, ctxNoWalk.UsedResources().Cpu+30)
	})
}

func TestHookFlagLineWithNilLinesAndLoadUnitHardening(t *testing.T) {
	r := New(io.Discard)
	mt := r.MainThread()

	// Strip line info from a compiled unit and run with HookFlagLine enabled.
	unit, _, err := r.CompileLuaChunk("no_lines", []byte(`local x = 1 + 2; return x`))
	require.NoError(t, err)
	unit.Lines = nil
	clos := r.LoadLuaUnit(unit, TableValue(r.GlobalEnv()))

	var hookCalls int
	hookFn := r.NewGoFunction(func(_ *Thread, c *GoCont) (Cont, error) {
		hookCalls++
		return c.Next(), nil
	}, "line_hook", 0, false, NoYieldAcross)
	mt.SetupHooks(DebugHooks{
		DebugHookFlags: HookFlagLine,
		Hook:           FunctionValue(hookFn),
	})
	defer mt.SetupHooks(DebugHooks{})

	term := NewTerminationWith(nil, 1, false)
	require.NoError(t, Call(mt, FunctionValue(clos), nil, term))
	assert.Equal(t, IntValue(3), term.Get(0))
	assert.Equal(t, 0, hookCalls)

	// RefactorCodeConsts must allocate a distinct slotCache slice.
	chunk2, err := r.CompileAndLoadLuaChunk("slot_copy", []byte(`return function(o) return o.x end`), TableValue(r.GlobalEnv()))
	require.NoError(t, err)
	term2 := NewTerminationWith(nil, 1, false)
	require.NoError(t, Call(mt, FunctionValue(chunk2), nil, term2))
	origCode := term2.Get(0).AsClosure().Code
	slimCode := r.RefactorCodeConsts(origCode)
	require.Len(t, slimCode.slotCache, len(origCode.slotCache))
	if len(slimCode.slotCache) > 0 {
		slimCode.slotCache[0].slot = 1234
		assert.NotEqual(t, uint16(1234), origCode.slotCache[0].slot)
	}

	// LoadLuaUnit must panic cleanly on malformed units.
	assert.Panics(t, func() {
		r.LoadLuaUnit(&code.Unit{}, NilValue)
	})
	assert.Panics(t, func() {
		r.LoadLuaUnit(&code.Unit{Constants: []code.Constant{code.Int(1)}}, NilValue)
	})
	assert.Panics(t, func() {
		r.LoadLuaUnit(&code.Unit{
			Code:      []code.Opcode{code.Call(r0)},
			Constants: []code.Constant{code.Code{Name: "bad_code_range", StartOffset: 0, EndOffset: 5, RegCount: 1}},
		}, NilValue)
	})
	assert.Panics(t, func() {
		r.LoadLuaUnit(&code.Unit{
			Code:      []code.Opcode{code.Call(r0)},
			Lines:     []int32{},
			Constants: []code.Constant{code.Code{Name: "bad_line_range", StartOffset: 0, EndOffset: 1, RegCount: 1}},
		}, NilValue)
	})
}

func TestShortStringValueZeroAllocAndSemantics(t *testing.T) {
	samples := []string{
		"",
		"a",
		"\x00",
		"ab",
		"\x00a",
		"a\x00",
		"abc",
		"abcd",
		"abcde",
		"abcdef",
		"abcdefg",
		"\x00\x00\x00\x00\x00\x00\x00",
		"\xff\xfe\xfd\xfc\xfb\xfa\xf9",
	}

	for _, s := range samples {
		v := StringValue(s)
		assert.Equal(t, StringType, v.Type())
		assert.Equal(t, "string", v.TypeName())
		assert.Equal(t, "string", v.CustomTypeName())
		assert.Equal(t, s, v.AsString())
		got, ok := v.TryString()
		assert.True(t, ok)
		assert.Equal(t, s, got)
		assert.Equal(t, s, v.Interface())
		ts, tsOK := v.ToString()
		assert.True(t, tsOK)
		assert.Equal(t, s, ts)

		cloned := StringValue(strings.Clone(s))
		assert.Equal(t, v, cloned, "Go == must hold for %q", s)
		assert.True(t, v.Equals(cloned), "Equals must hold for %q", s)
		assert.Equal(t, v.Hash(), cloned.Hash(), "Hash must match for %q", s)
	}

	// Short string creation must not allocate.
	allocs := testing.AllocsPerRun(100, func() {
		_ = StringValue("")
		_ = StringValue("a")
		_ = StringValue("ab")
		_ = StringValue("abcdefg")
	})
	assert.Zero(t, allocs, "short StringValue should allocate 0 times")

	// Repeated AsString/TryString on a hot short string or any alternating pair
	// (which always fits in the 2-way bucket regardless of hash seed) must not allocate.
	hot := StringValue("hp_val")
	_ = hot.AsString()
	hotAllocs := testing.AllocsPerRun(100, func() {
		if hot.AsString() != "hp_val" {
			t.Fatal("mismatch")
		}
	})
	assert.Zero(t, hotAllocs)

	hotAlt1 := StringValue("aau")
	hotAlt2 := StringValue("afd")
	_ = hotAlt1.AsString()
	_ = hotAlt2.AsString()
	pairAllocs := testing.AllocsPerRun(100, func() {
		if hotAlt1.AsString() != "aau" || hotAlt2.AsString() != "afd" {
			t.Fatal("mismatch")
		}
	})
	assert.Zero(t, pairAllocs)

	// OpStr2 must execute with 0 allocations and produce the exact 2-byte string.
	r := New(io.Discard)
	mt := r.MainThread()
	str2Code := &Code{
		code: []code.Opcode{
			code.LoadStr2(r1, []byte{'x', 'y'}),
			code.Push(r0, r1),
			code.TailCall(r0),
		},
		RegCount: 2,
	}
	str2Code.regClass, str2Code.regSize = poolClass(int(str2Code.RegCount))
	str2Code.frameMem = frameMemBytes(str2Code.RegCount)
	require.NoError(t, str2Code.verify())
	clos := NewClosure(r, str2Code)
	term := NewTerminationWith(nil, 1, false)
	require.NoError(t, Call(mt, FunctionValue(clos), nil, term))
	assert.Equal(t, StringValue("xy"), term.Get(0))
	assert.Equal(t, "xy", term.Get(0).AsString())

	// Short string Concat (<= 7 bytes) must not allocate.
	a, b := StringValue("foo"), StringValue("bar")
	concatAllocs := testing.AllocsPerRun(100, func() {
		res, concatErr := Concat(mt, a, b)
		if concatErr != nil || res != StringValue("foobar") {
			t.Fatal("concat failed")
		}
	})
	assert.Zero(t, concatAllocs)

	// Cold mixed-length short/long string comparisons (Lt and le) must not allocate.
	shortA, shortZ, longM := StringValue("ab"), StringValue("zz"), StringValue("abcdefgh")
	cmpAllocs := testing.AllocsPerRun(100, func() {
		lt1, err1 := Lt(mt, shortA, longM)
		lt2, err2 := Lt(mt, longM, shortZ)
		le1, err3 := le(mt, shortA, longM)
		le2, err4 := le(mt, longM, shortA)
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil || !lt1 || !lt2 || !le1 || le2 {
			t.Fatal("unexpected mixed string comparison result")
		}
	})
	assert.Zero(t, cmpAllocs)

	// Concurrent decodeShortString across many distinct short strings must be race-free.
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := range 500 {
				s := fmt.Sprintf("w%d_%d", worker, i)
				v := StringValue(s)
				if v.AsString() != s {
					t.Errorf("got %q, want %q", v.AsString(), s)
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestInlineArithmeticAndComparisonFastPaths(t *testing.T) {
	r := New(io.Discard)
	mt := r.MainThread()
	env := r.GlobalEnv()
	r.SetTable(env, StringValue("nan"), FloatValue(math.NaN()))
	r.SetTable(env, StringValue("negzero"), FloatValue(math.Copysign(0, -1)))
	r.SetTable(env, StringValue("minint"), IntValue(math.MinInt64))
	r.SetTable(env, StringValue("maxint"), IntValue(math.MaxInt64))

	chunk, err := r.CompileAndLoadLuaChunk("fast_paths", []byte(`
		local a = 1.5 + 2.25
		local b = 5.5 - 1.25
		local c = 2.5 * 4.0

		local eqZero = false; if negzero == 0.0 then eqZero = true end
		local eqNan = false; if nan == nan then eqNan = true end
		local neqNan = false; if nan ~= nan then neqNan = true end
		local ltNan = false; if nan < 1.0 then ltNan = true end
		local leNan = false; if nan <= 1.0 then leNan = true end
		local ltSigned = false; if minint < maxint then ltSigned = true end
		local leSigned = false; if minint <= maxint then leSigned = true end
		local gtSigned = false; if maxint < minint then gtSigned = true end
		local ltFloat = false; if -1.5 < 0.5 then ltFloat = true end
		local leZero = false; if negzero <= 0.0 then leZero = true end

		return a, b, c, eqZero, eqNan, neqNan, ltNan, leNan, ltSigned, leSigned, gtSigned, ltFloat, leZero
	`), TableValue(env))
	require.NoError(t, err)

	term := NewTerminationWith(nil, 13, false)
	require.NoError(t, Call(mt, FunctionValue(chunk), nil, term))
	assert.Equal(t, FloatValue(3.75), term.Get(0))
	assert.Equal(t, FloatValue(4.25), term.Get(1))
	assert.Equal(t, FloatValue(10.0), term.Get(2))
	assert.Equal(t, BoolValue(true), term.Get(3))
	assert.Equal(t, BoolValue(false), term.Get(4))
	assert.Equal(t, BoolValue(true), term.Get(5))
	assert.Equal(t, BoolValue(false), term.Get(6))
	assert.Equal(t, BoolValue(false), term.Get(7))
	assert.Equal(t, BoolValue(true), term.Get(8))
	assert.Equal(t, BoolValue(true), term.Get(9))
	assert.Equal(t, BoolValue(false), term.Get(10))
	assert.Equal(t, BoolValue(true), term.Get(11))
	assert.Equal(t, BoolValue(true), term.Get(12))
}

func TestPushContextZeroAllocations(t *testing.T) {
	r := New(io.Discard)
	def := RuntimeContextDef{
		HardLimits: RuntimeResources{Cpu: 1000, Memory: 4096},
	}
	// Warm up root.
	r.PushContext(def)
	r.PopContext()

	// PushContext itself (without keeping PopContext's returned interface) must not allocate.
	allocs := testing.AllocsPerRun(100, func() {
		r.PushContext(def)
		r.PushContext(def)
		r.PushContext(def)
		// Restore manually via PopContext would allocate contextSnapshot; test PushContext nesting + ResetRoot.
		r.ResetRoot(RuntimeResources{}, 0)
	})
	assert.Zero(t, allocs, "PushContext must not allocate on the heap")

	// Verify Parent() chain and resource propagation across >4 nested levels.
	r.ResetRoot(RuntimeResources{Cpu: 10_000, Memory: 10_000}, 0)
	for range 6 {
		r.PushContext(RuntimeContextDef{
			HardLimits: RuntimeResources{Cpu: 5_000, Memory: 5_000},
		})
	}
	depth := 0
	for p := r.Parent(); p != nil; p = p.Parent() {
		depth++
	}
	assert.Equal(t, 6, depth)
	r.RequireCPU(42)
	for range 6 {
		popped := r.PopContext()
		require.NotNil(t, popped)
		assert.Equal(t, StatusDone, popped.Status())
	}
	assert.Nil(t, r.Parent())
	assert.Equal(t, uint64(42), r.UsedResources().Cpu)

	// Verify SetStopLevel on parent propagates after child pops.
	r.PushContext(RuntimeContextDef{HardLimits: RuntimeResources{Cpu: 100}})
	r.PushContext(RuntimeContextDef{HardLimits: RuntimeResources{Cpu: 100}})
	r.Parent().SetStopLevel(SoftStop)
	r.PopContext()
	assert.True(t, r.Due())
	r.PopContext()

	// Spilling past the 4-element inline parentBuf must clear parentBuf so discarded
	// message handlers are not retained after contexts pop.
	handler := r.NewGoFunction(func(_ *Thread, c *GoCont) (Cont, error) {
		return c.Next(), nil
	}, "msg_handler", 1, false, NoYieldAcross)
	r.ResetRoot(RuntimeResources{}, 0)
	r.PushContext(RuntimeContextDef{MessageHandler: handler})
	for range 4 {
		r.PushContext(RuntimeContextDef{})
	}
	for range 5 {
		r.PopContext()
	}
	for i := range r.parentBuf {
		assert.Nil(t, r.parentBuf[i].messageHandler, "parentBuf[%d] must not retain discarded messageHandler", i)
	}
}

func TestSlotCacheDeterminismAcrossCalls(t *testing.T) {
	r := New(io.Discard)
	mt := r.MainThread()

	chunk, err := r.CompileAndLoadLuaChunk("slotcache_det", []byte(`
		return function(tbl)
			return tbl.b
		end
	`), TableValue(r.GlobalEnv()))
	require.NoError(t, err)

	term := NewTerminationWith(nil, 1, false)
	require.NoError(t, Call(mt, FunctionValue(chunk), nil, term))
	fn := term.Get(0)

	makeTable := func() *Table {
		tbl := r.NewTableWithCapacity(0, 9)
		for i, k := range []string{"b", "c", "d", "f", "g", "j", "l", "p", "r"} {
			r.SetTable(tbl, StringValue(k), IntValue(int64(i+1)))
		}
		return tbl
	}

	callOnce := func() uint64 {
		tbl := makeTable()
		res := NewTerminationWith(nil, 1, false)
		ctx, callErr := mt.CallContext(RuntimeContextDef{
			HardLimits: RuntimeResources{Cpu: 1000},
		}, func() error {
			return Call(mt, fn, []Value{TableValue(tbl)}, res)
		})
		require.NoError(t, callErr)
		assert.Equal(t, IntValue(1), res.Get(0))
		return ctx.UsedResources().Cpu
	}

	coldCPU := callOnce()
	warmCPU := callOnce()
	assert.Equal(t, coldCPU, warmCPU, "cold and warm calls must charge identical CPU")
}

func TestArrayGrowthCPUFailurePreservesExistingEntries(t *testing.T) {
	r := New(io.Discard)
	mt := r.MainThread()

	tbl := r.NewTableWithCapacity(4, 1)
	r.SetTable(tbl, IntValue(1), StringValue("one"))
	r.SetTable(tbl, IntValue(2), StringValue("two"))
	r.SetTable(tbl, IntValue(6), StringValue("six"))

	_, err := mt.CallContext(RuntimeContextDef{
		HardLimits: RuntimeResources{Cpu: 6},
	}, func() error {
		r.SetTable(tbl, IntValue(5), StringValue("five"))
		return nil
	})
	var termErr ContextTerminationError
	require.ErrorAs(t, err, &termErr)
	assert.Equal(t, TerminationCPULimit, termErr.Kind())

	assert.Equal(t, StringValue("one"), tbl.Get(IntValue(1)))
	assert.Equal(t, StringValue("two"), tbl.Get(IntValue(2)))
	assert.Equal(t, StringValue("six"), tbl.Get(IntValue(6)), "existing hash entry must not be shadowed after failed array growth")

	// Rejected insertion when array growth fits but hash cleanup exceeds memory limit
	// must leave the hash part untouched so an active table iterator does not skip keys.
	iterTbl := r.NewTableWithCapacity(4, 2)
	r.SetTable(iterTbl, IntValue(1), StringValue("one"))
	r.SetTable(iterTbl, IntValue(2), StringValue("two"))
	r.SetTable(iterTbl, IntValue(6), StringValue("six"))
	r.SetTable(iterTbl, StringValue("x"), StringValue("ex"))

	// Walk iterator until "x" is yielded, then pause.
	seen := map[Value]Value{}
	var k Value
	for {
		var v Value
		var ok bool
		k, v, ok = iterTbl.Next(k)
		require.True(t, ok)
		require.False(t, k.IsNil())
		seen[k] = v
		if k == StringValue("x") {
			break
		}
	}

	_, err = mt.CallContext(RuntimeContextDef{
		HardLimits: RuntimeResources{Memory: 8*uint64(unsafe.Sizeof(Value{})) + 1},
	}, func() error {
		r.SetTable(iterTbl, IntValue(5), StringValue("five"))
		return nil
	})
	require.ErrorAs(t, err, &termErr)
	assert.Equal(t, TerminationMemoryLimit, termErr.Kind())

	// Resume iteration from "x": all remaining existing keys (including 6) must be visited.
	for {
		var v Value
		var ok bool
		k, v, ok = iterTbl.Next(k)
		require.True(t, ok)
		if k.IsNil() {
			break
		}
		seen[k] = v
	}
	assert.Equal(t, StringValue("six"), seen[IntValue(6)], "active iterator must not skip key 6 after quota-rejected insertion")
	assert.True(t, iterTbl.Get(IntValue(5)).IsNil())

	// Full-table growth + hash insert must also stay atomic: sweep tight CPU limits around
	// the growth boundary so any CPU failure while inserting "o" leaves active iterators intact.
	for limit := uint64(1); limit <= 60; limit++ {
		clone := r.NewTableWithCapacity(0, 16)
		r.SetTable(clone, IntValue(2), StringValue("two"))
		r.SetTable(clone, IntValue(3), StringValue("three"))
		for ch := byte('a'); ch <= 'n'; ch++ {
			s := string([]byte{ch})
			r.SetTable(clone, StringValue(s), StringValue(s))
		}
		visited := map[Value]Value{}
		var ck Value
		for {
			var cv Value
			var ok bool
			ck, cv, ok = clone.Next(ck)
			require.True(t, ok)
			require.False(t, ck.IsNil())
			visited[ck] = cv
			if ck == StringValue("b") {
				break
			}
		}
		_, insErr := mt.CallContext(RuntimeContextDef{
			HardLimits: RuntimeResources{Cpu: limit},
		}, func() error {
			r.SetTable(clone, StringValue("o"), StringValue("o"))
			return nil
		})
		if insErr != nil {
			for {
				var cv Value
				var ok bool
				ck, cv, ok = clone.Next(ck)
				require.True(t, ok)
				if ck.IsNil() {
					break
				}
				visited[ck] = cv
			}
			assert.Equal(t, StringValue("two"), visited[IntValue(2)], "limit=%d skipped key 2", limit)
			assert.Equal(t, StringValue("three"), visited[IntValue(3)], "limit=%d skipped key 3", limit)
			assert.True(t, clone.Get(StringValue("o")).IsNil(), "limit=%d partially inserted key o", limit)
		}
	}
}

func TestPoppedContextParentRemainsImmutable(t *testing.T) {
	r := New(io.Discard)
	mt := r.MainThread()

	var innerCtx RuntimeContext
	_, outerErr := mt.CallContext(RuntimeContextDef{
		HardLimits: RuntimeResources{Cpu: 100},
	}, func() error {
		var innerErr error
		innerCtx, innerErr = mt.CallContext(RuntimeContextDef{
			HardLimits: RuntimeResources{Cpu: 50},
		}, func() error {
			mt.RequireCPU(5)
			return nil
		})
		require.NoError(t, innerErr)
		require.NotNil(t, innerCtx.Parent())
		assert.Equal(t, uint64(100), innerCtx.Parent().HardLimits().Cpu)
		return nil
	})
	require.NoError(t, outerErr)

	// After outer exits to the unlimited root, innerCtx.Parent() must still reflect outer.
	require.NotNil(t, innerCtx.Parent())
	assert.Equal(t, uint64(100), innerCtx.Parent().HardLimits().Cpu)
	require.NotNil(t, innerCtx.Parent().Parent())
	assert.Equal(t, uint64(0), innerCtx.Parent().Parent().HardLimits().Cpu)
	assert.Nil(t, innerCtx.Parent().Parent().Parent())

	// Even after pushing a sibling context, innerCtx.Parent() must not change.
	r.PushContext(RuntimeContextDef{HardLimits: RuntimeResources{Cpu: 555}})
	assert.Equal(t, uint64(100), innerCtx.Parent().HardLimits().Cpu)
	r.PopContext()
}

func TestHardStoppingParentTerminatesChildImmediately(t *testing.T) {
	r := New(io.Discard)
	mt := r.MainThread()

	postStopRan := false
	outerCtx, outerErr := mt.CallContext(RuntimeContextDef{
		HardLimits: RuntimeResources{Cpu: 1000},
	}, func() error {
		_, innerErr := mt.CallContext(RuntimeContextDef{
			HardLimits: RuntimeResources{Cpu: 500},
		}, func() error {
			mt.RequireCPU(7)
			mt.Parent().SetStopLevel(HardStop)
			mt.RequireCPU(1)
			postStopRan = true
			return nil
		})
		return innerErr
	})

	assert.False(t, postStopRan, "post-stop code in child must not execute after parent HardStop")
	var termErr ContextTerminationError
	require.ErrorAs(t, outerErr, &termErr)
	assert.Equal(t, TerminationForceKill, termErr.Kind())
	require.NotNil(t, outerCtx)
	assert.Equal(t, uint64(7), outerCtx.UsedResources().Cpu, "child usage must roll up to enclosing context on parent HardStop")

	// Even if a callback recovers the immediate panic from Parent().SetStopLevel(HardStop),
	// the active child must remain killed and panic on the next resource charge.
	postRecoverRan := false
	_, outerErr2 := mt.CallContext(RuntimeContextDef{
		HardLimits: RuntimeResources{Cpu: 1000},
	}, func() error {
		_, innerErr := mt.CallContext(RuntimeContextDef{
			HardLimits: RuntimeResources{Cpu: 500},
		}, func() error {
			func() {
				defer func() { _ = recover() }()
				mt.Parent().SetStopLevel(HardStop)
			}()
			mt.RequireCPU(1)
			postRecoverRan = true
			return nil
		})
		return innerErr
	})
	assert.False(t, postRecoverRan, "child must still terminate after recovering parent HardStop panic")
	require.ErrorAs(t, outerErr2, &termErr)
	assert.Equal(t, TerminationForceKill, termErr.Kind())
}

func TestMetatableMissDeterminismAcrossCalls(t *testing.T) {
	r := New(io.Discard)
	installBaseTestHelpers(r)
	mt := r.MainThread()
	env := r.GlobalEnv()

	// Build a shared 16-slot library-like table where "__index" is absent and hashes into a chain.
	sharedMeta := r.NewTable()
	for i, name := range []string{
		"byte", "char", "find", "format", "gmatch", "gsub", "len", "lower",
		"match", "pack", "packsize", "rep", "reverse", "sub", "unpack", "upper",
	} {
		r.SetTable(sharedMeta, StringValue(name), IntValue(int64(i+1)))
	}
	r.SetTable(env, StringValue("sharedMeta"), TableValue(sharedMeta))

	chunk, err := r.CompileAndLoadLuaChunk("meta_miss_det", []byte(`
		local t = setmetatable({}, sharedMeta)
		return t.missing
	`), TableValue(env))
	require.NoError(t, err)

	bracketChunk, err := r.CompileAndLoadLuaChunk("meta_miss_bracket", []byte(`
		local t = setmetatable({}, sharedMeta)
		return t[1]
	`), TableValue(env))
	require.NoError(t, err)

	evalCPU := func(clos *Closure) uint64 {
		res := NewTerminationWith(nil, 1, false)
		ctx, callErr := mt.CallContext(RuntimeContextDef{
			HardLimits: RuntimeResources{Cpu: 1000},
		}, func() error {
			return Call(mt, FunctionValue(clos), nil, res)
		})
		require.NoError(t, callErr)
		assert.True(t, res.Get(0).IsNil())
		return ctx.UsedResources().Cpu
	}

	firstCPU := evalCPU(chunk)
	secondCPU := evalCPU(chunk)
	assert.Equal(t, firstCPU, secondCPU, "repeated metatable misses must charge identical CPU")

	// Interleaving a non-constant-key lookup (which goes through Table.metaField)
	// must not alter the CPU cost of subsequent constant-key lookups either, and
	// bracket lookup itself must meter metatable collision probes consistently.
	bracketCPU1 := evalCPU(bracketChunk)
	bracketCPU2 := evalCPU(bracketChunk)
	assert.Equal(t, bracketCPU1, bracketCPU2, "repeated bracket metatable misses must charge identical CPU")

	emptyMeta := r.NewTable()
	r.SetTable(env, StringValue("emptyMeta"), TableValue(emptyMeta))
	emptyBracketChunk, err := r.CompileAndLoadLuaChunk("meta_miss_empty_bracket", []byte(`
		local t = setmetatable({}, emptyMeta)
		return t[1]
	`), TableValue(env))
	require.NoError(t, err)
	assert.Greater(t, bracketCPU1, evalCPU(emptyBracketChunk), "bracket lookup must charge CPU for metatable collision probes")

	thirdCPU := evalCPU(chunk)
	assert.Equal(t, firstCPU, thirdCPU, "Table.metaField must not change subsequent indexStringAt CPU")

	// Rebuilding a metatable's hash slots must clear metaAbsent so warmed and cold
	// metatables with identical entries and slot layouts charge identical CPU.
	buildMeta := func() (*Table, *Table) {
		meta := r.NewTableWithCapacity(0, 16)
		r.SetTable(meta, StringValue("k13"), IntValue(1))
		r.SetTable(meta, StringValue("k39"), IntValue(2))
		r.SetTable(meta, StringValue("__index"), IntValue(3))
		r.SetTable(meta, IntValue(2), IntValue(4))
		r.SetTable(meta, StringValue("__index"), NilValue)
		tbl := r.NewTable()
		tbl.SetMetatable(meta)
		return tbl, meta
	}
	warmTbl, warmMeta := buildMeta()
	coldTbl, coldMeta := buildMeta()

	// Warm only warmTbl before both metatables rebuild via inserting integer key 1.
	_, err = Index(mt, TableValue(warmTbl), IntValue(1))
	require.NoError(t, err)
	r.SetTable(warmMeta, IntValue(1), IntValue(5))
	r.SetTable(coldMeta, IntValue(1), IntValue(5))

	runIndex := func(tbl *Table) (uint64, error) {
		ctx, callErr := mt.CallContext(RuntimeContextDef{
			HardLimits: RuntimeResources{Cpu: 100},
		}, func() error {
			_, idxErr := Index(mt, TableValue(tbl), IntValue(1))
			return idxErr
		})
		return ctx.UsedResources().Cpu, callErr
	}
	warmCPU, warmErr := runIndex(warmTbl)
	coldCPU, coldErr := runIndex(coldTbl)
	require.NoError(t, warmErr)
	require.NoError(t, coldErr)
	assert.Equal(t, coldCPU, warmCPU, "metatable rebuild must clear metaAbsent for identical CPU metering")
}

func TestSavedParentReferenceValidAfterChildAndOuterExit(t *testing.T) {
	r := New(io.Discard)
	mt := r.MainThread()

	var savedParent RuntimeContext
	_, outerErr := mt.CallContext(RuntimeContextDef{
		HardLimits: RuntimeResources{Cpu: 100},
	}, func() error {
		_, innerErr := mt.CallContext(RuntimeContextDef{
			HardLimits: RuntimeResources{Cpu: 50},
		}, func() error {
			savedParent = mt.Parent()
			require.NotNil(t, savedParent)
			assert.Equal(t, uint64(100), savedParent.HardLimits().Cpu)
			mt.RequireCPU(7)
			return nil
		})
		require.NoError(t, innerErr)

		// After the inner CallContext returns while outer is still live, savedParent
		// must remain valid and reflect the live outer context without panicking.
		assert.Equal(t, uint64(100), savedParent.HardLimits().Cpu)
		assert.Equal(t, uint64(7), savedParent.UsedResources().Cpu)
		require.NotNil(t, savedParent.Parent())
		assert.Equal(t, uint64(0), savedParent.Parent().HardLimits().Cpu)
		return nil
	})
	require.NoError(t, outerErr)

	// After outer also exits and a sibling context pushes, savedParent must remain safe,
	// detach its manager pointer (so it does not retain Runtime), and keep original limits.
	view, ok := savedParent.(*parentContextView)
	require.True(t, ok)
	assert.Nil(t, view.manager, "detached parent handle must clear manager pointer to avoid retaining Runtime")
	assert.Equal(t, uint64(100), savedParent.HardLimits().Cpu)
	r.PushContext(RuntimeContextDef{HardLimits: RuntimeResources{Cpu: 777}})
	assert.Equal(t, uint64(100), savedParent.HardLimits().Cpu)
	r.PopContext()

	// SoftStop set via one Parent() reference must stay Due() on all references after both contexts pop.
	r.PushContext(RuntimeContextDef{HardLimits: RuntimeResources{Cpu: 100}})
	r.PushContext(RuntimeContextDef{HardLimits: RuntimeResources{Cpu: 50}})
	softParent1 := r.Parent()
	softParent2 := r.Parent()
	assert.Same(t, softParent1, softParent2)
	softParent2.SetStopLevel(SoftStop)
	assert.True(t, softParent1.Due())
	r.PopContext()
	assert.True(t, softParent1.Due())
	r.PopContext()
	assert.True(t, softParent1.Due(), "retained parent reference must remain Due() after parent exits")
}

func TestHardStoppingRootReturnsErrorWithoutTeardownPanic(t *testing.T) {
	r := New(io.Discard)
	mt := r.MainThread()

	postStopRan := false
	ctx, err := mt.CallContext(RuntimeContextDef{
		HardLimits: RuntimeResources{Cpu: 1000},
	}, func() error {
		mt.Parent().SetStopLevel(HardStop)
		postStopRan = true
		return nil
	})
	assert.False(t, postStopRan)
	require.NotNil(t, ctx)
	assert.Equal(t, StatusKilled, ctx.Status())
	var termErr ContextTerminationError
	require.ErrorAs(t, err, &termErr)
	assert.Equal(t, TerminationForceKill, termErr.Kind())

	// Same when the parent was installed via WithRuntimeContext (no enclosing CallContext).
	r2 := New(io.Discard, WithRuntimeContext(RuntimeContextDef{
		HardLimits: RuntimeResources{Cpu: 1000},
	}))
	mt2 := r2.MainThread()
	postStopRan2 := false
	ctx2, err2 := mt2.CallContext(RuntimeContextDef{
		HardLimits: RuntimeResources{Cpu: 500},
	}, func() error {
		mt2.RequireCPU(5)
		mt2.Parent().SetStopLevel(HardStop)
		postStopRan2 = true
		return nil
	})
	assert.False(t, postStopRan2)
	require.NotNil(t, ctx2)
	assert.Equal(t, StatusKilled, ctx2.Status())
	require.ErrorAs(t, err2, &termErr)
	assert.Equal(t, TerminationForceKill, termErr.Kind())
	assert.Equal(t, uint64(5), r2.UsedResources().Cpu)

	// Hard-stopping a manually pushed intermediate context B inside CallContext A must
	// return a termination error from C without aborting the live ancestor CallContext A.
	r3 := New(io.Discard)
	mt3 := r3.MainThread()
	ancestorContinued := false
	_, errA := mt3.CallContext(RuntimeContextDef{}, func() error {
		var errC error
		func() {
			r3.PushContext(RuntimeContextDef{})
			defer r3.PopContext()
			_, errC = mt3.CallContext(RuntimeContextDef{}, func() error {
				mt3.Parent().SetStopLevel(HardStop)
				return nil
			})
		}()
		require.ErrorAs(t, errC, &termErr)
		assert.Equal(t, TerminationForceKill, termErr.Kind())
		ancestorContinued = true
		return nil
	})
	require.NoError(t, errA)
	assert.True(t, ancestorContinued, "live ancestor CallContext A must continue after manually pushed B is popped")
}
