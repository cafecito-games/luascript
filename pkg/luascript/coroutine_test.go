package luascript_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

func TestCoroutineLifecycleAndStatusTransitions(t *testing.T) {
	source := `
		local mainThread, isMain = coroutine.running()
		assert(type(mainThread) == "thread")
		assert(isMain == true)
		assert(coroutine.status(mainThread) == "running")
		assert(coroutine.isyieldable() == false)
		assert(coroutine.isyieldable(mainThread) == false)

		local log = {}
		local co
		co = coroutine.create(function(a, b)
			local cur, curIsMain = coroutine.running()
			assert(cur == co)
			assert(curIsMain == false)
			assert(coroutine.status(co) == "running")
			assert(coroutine.status(mainThread) == "normal")
			assert(coroutine.isyieldable() == true)
			assert(coroutine.isyieldable(co) == true)
			assert(coroutine.isyieldable(mainThread) == false)

			log[#log + 1] = a + b
			local x, y = coroutine.yield(a * 2, b * 2)
			log[#log + 1] = x .. ":" .. y
			return "done", x .. y
		end)

		assert(type(co) == "thread")
		assert(coroutine.status(co) == "suspended")
		assert(coroutine.isyieldable(co) == true)

		local ok1, r1, r2 = coroutine.resume(co, 3, 4)
		assert(ok1 == true and r1 == 6 and r2 == 8)
		assert(coroutine.status(co) == "suspended")

		local ok2, r3, r4 = coroutine.resume(co, "hi", "there")
		assert(ok2 == true and r3 == "done" and r4 == "hithere")
		assert(coroutine.status(co) == "dead")

		local ok3, err3 = coroutine.resume(co)
		assert(ok3 == false and err3 == "cannot resume dead coroutine")

		return log[1], log[2]
	`

	chunk, err := luascript.Compile("lifecycle.lua", []byte(source), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	res, err := instance.Eval(chunk, luascript.CallOptions{})
	require.NoError(t, err)
	require.Len(t, res.Values, 2)
	v1, ok := res.Values[0].AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(7), v1)
	v2, ok := res.Values[1].AsString()
	require.True(t, ok)
	assert.Equal(t, "hi:there", v2)
}

func TestCoroutineNestedAndCrossResumption(t *testing.T) {
	source := `
		local trace = {}
		local c = coroutine.create(function(v)
			trace[#trace + 1] = "c1:" .. v
			local v2 = coroutine.yield(v + 1)
			trace[#trace + 1] = "c2:" .. v2
			return v2 + 10
		end)

		local b
		b = coroutine.create(function()
			trace[#trace + 1] = "b1"
			local ok, r1 = coroutine.resume(c, 10)
			assert(ok and r1 == 11)
			assert(coroutine.status(c) == "suspended")
			local fromA = coroutine.yield("fromB:" .. r1)
			trace[#trace + 1] = "b2:" .. fromA
			return "bDone"
		end)

		local a
		a = coroutine.create(function()
			local ok1, r1 = coroutine.resume(b)
			assert(ok1 and r1 == "fromB:11")
			assert(coroutine.status(b) == "suspended")
			-- Cross-resumption: A resumes C (which B previously resumed)
			local ok2, r2 = coroutine.resume(c, 20)
			assert(ok2 and r2 == 30)
			assert(coroutine.status(c) == "dead")
			local ok3, r3 = coroutine.resume(b, "resumeB")
			assert(ok3 and r3 == "bDone")
			assert(coroutine.status(b) == "dead")
			return r2, r3
		end)

		local ok, x, y = coroutine.resume(a)
		assert(ok and x == 30 and y == "bDone")
		return table.concat(trace, ",")
	`

	chunk, err := luascript.Compile("nested.lua", []byte(source), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	res, err := instance.Eval(chunk, luascript.CallOptions{})
	require.NoError(t, err)
	got, ok := res.First().AsString()
	require.True(t, ok)
	assert.Equal(t, "b1,c1:10,c2:20,b2:resumeB", got)
}

func TestCoroutineResumeNonSuspendedFailsGracefully(t *testing.T) {
	source := `
		local mainThread = coroutine.running()
		local okMain, errMain = coroutine.resume(mainThread)
		assert(okMain == false and errMain == "cannot resume non-suspended coroutine")

		local selfCo
		selfCo = coroutine.create(function()
			local okSelf, errSelf = coroutine.resume(selfCo)
			assert(okSelf == false and errSelf == "cannot resume non-suspended coroutine")
			local okNormal, errNormal = coroutine.resume(mainThread)
			assert(okNormal == false and errNormal == "cannot resume non-suspended coroutine")
			return "ok"
		end)
		local ok, val = coroutine.resume(selfCo)
		assert(ok and val == "ok")
		return val
	`

	chunk, err := luascript.Compile("nonsuspended.lua", []byte(source), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	res, err := instance.Eval(chunk, luascript.CallOptions{})
	require.NoError(t, err)
	got, ok := res.First().AsString()
	require.True(t, ok)
	assert.Equal(t, "ok", got)
}

func TestCoroutineWrapValuesAndErrorPropagation(t *testing.T) {
	source := `
		local gen = coroutine.wrap(function(start)
			for i = start, start + 2 do
				coroutine.yield(i, i * 10)
			end
			return "end"
		end)

		local a, b = gen(1)
		assert(a == 1 and b == 10)
		local c, d = gen()
		assert(c == 2 and d == 20)
		local e, f = gen()
		assert(e == 3 and f == 30)
		assert(gen() == "end")

		-- Resuming dead wrapped coroutine raises error
		local okDead, errDead = pcall(gen)
		assert(okDead == false)
		assert(string.find(errDead, "cannot resume dead coroutine", 1, true) ~= nil)

		-- Error inside wrapped coroutine is catchable by pcall
		local failing = coroutine.wrap(function()
			coroutine.yield("first")
			error("wrap boom")
		end)
		assert(failing() == "first")
		local okFail, errFail = pcall(failing)
		assert(okFail == false)
		assert(string.find(errFail, "wrap boom", 1, true) ~= nil)

		-- Error inside wrapped coroutine invokes caller's xpcall message handler
		local handlerCalled = false
		local failing2 = coroutine.wrap(function()
			error("xpcall boom")
		end)
		local okXP, errXP = xpcall(failing2, function(msg)
			handlerCalled = true
			return "handled:" .. tostring(msg)
		end)
		assert(okXP == false)
		assert(handlerCalled == true)
		assert(string.find(errXP, "handled:", 1, true) ~= nil)
		assert(string.find(errXP, "xpcall boom", 1, true) ~= nil)

		return true
	`

	chunk, err := luascript.Compile("wrap.lua", []byte(source), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	res, err := instance.Eval(chunk, luascript.CallOptions{})
	require.NoError(t, err)
	got, ok := res.First().AsBool()
	require.True(t, ok)
	assert.True(t, got)
}

func TestCoroutineYieldAcrossPcallAndGoBoundaries(t *testing.T) {
	source := `
		-- Yield across pcall and xpcall succeeds
		local co = coroutine.create(function()
			local ok1, r1 = pcall(function()
				assert(coroutine.isyieldable() == true)
				local v = coroutine.yield("in_pcall")
				return v * 2
			end)
			assert(ok1 == true and r1 == 20)

			local ok2, r2 = xpcall(function()
				assert(coroutine.isyieldable() == true)
				local v = coroutine.yield("in_xpcall")
				error("after_yield_" .. v)
			end, function(e)
				return "xp:" .. tostring(e)
			end)
			assert(ok2 == false)
			assert(string.find(r2, "xp:", 1, true) ~= nil)
			assert(string.find(r2, "after_yield_7", 1, true) ~= nil)
			return "all_good"
		end)

		local ok, v = coroutine.resume(co)
		assert(ok and v == "in_pcall")
		ok, v = coroutine.resume(co, 10)
		assert(ok and v == "in_xpcall")
		ok, v = coroutine.resume(co, 7)
		assert(ok and v == "all_good")

		-- Yield from main thread fails
		local okMain, errMain = pcall(coroutine.yield)
		assert(okMain == false)
		assert(string.find(errMain, "attempt to yield from outside a coroutine", 1, true) ~= nil)

		-- Yield across table.sort comparator fails and isyieldable is false
		local sortCo = coroutine.create(function()
			local t = {3, 1, 2}
			table.sort(t, function(a, b)
				assert(coroutine.isyieldable() == false)
				coroutine.yield()
				return a < b
			end)
		end)
		local okSort, errSort = coroutine.resume(sortCo)
		assert(okSort == false)
		assert(string.find(errSort, "attempt to yield across a Go-call boundary", 1, true) ~= nil)

		-- Yield across string.gsub callback fails and isyieldable is false
		local gsubCo = coroutine.create(function()
			string.gsub("abc", "a", function()
				assert(coroutine.isyieldable() == false)
				coroutine.yield()
				return "x"
			end)
		end)
		local okGsub, errGsub = coroutine.resume(gsubCo)
		assert(okGsub == false)
		assert(string.find(errGsub, "attempt to yield across a Go-call boundary", 1, true) ~= nil)

		-- Yield across __index metamethod fails and isyieldable is false
		local metaCo = coroutine.create(function()
			local obj = setmetatable({}, {
				__index = function()
					assert(coroutine.isyieldable() == false)
					coroutine.yield()
					return 1
				end,
			})
			return obj.key
		end)
		local okMeta, errMeta = coroutine.resume(metaCo)
		assert(okMeta == false)
		assert(string.find(errMeta, "attempt to yield across a Go-call boundary", 1, true) ~= nil)

		-- Error in __index inside coroutine can still be caught by pcall inside coroutine
		local metaErrCo = coroutine.create(function()
			local obj = setmetatable({}, {
				__index = function() error("meta_err") end,
			})
			local okInner, errInner = pcall(function() return obj.key end)
			assert(okInner == false)
			assert(string.find(errInner, "meta_err", 1, true) ~= nil)
			return "recovered"
		end)
		local okMetaErr, valMetaErr = coroutine.resume(metaErrCo)
		assert(okMetaErr == true and valMetaErr == "recovered")

		-- Resuming another coroutine inside table.sort comparator works
		local helperCo = coroutine.create(function()
			local t = {3, 1, 2}
			table.sort(t, function(a, b)
				local inner = coroutine.create(function(x, y)
					local z = coroutine.yield(x < y)
					return z
				end)
				local okI, resI = coroutine.resume(inner, a, b)
				assert(okI)
				local okI2, resI2 = coroutine.resume(inner, resI)
				assert(okI2)
				return resI2
			end)
			return t[1], t[2], t[3]
		end)
		local okH, h1, h2, h3 = coroutine.resume(helperCo)
		assert(okH and h1 == 1 and h2 == 2 and h3 == 3)

		return true
	`

	chunk, err := luascript.Compile("boundaries.lua", []byte(source), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	res, err := instance.Eval(chunk, luascript.CallOptions{})
	require.NoError(t, err)
	got, ok := res.First().AsBool()
	require.True(t, ok)
	assert.True(t, got)
}

func TestCoroutineToBeClosedAndClose(t *testing.T) {
	source := `
		local events = {}
		local function makeGuard(name, failMsg)
			return setmetatable({}, {
				__close = function(_, err)
					events[#events + 1] = name .. ":" .. tostring(err)
					if failMsg then
						error(failMsg)
					end
				end,
			})
		end

		-- 1. Yielding keeps <close> open; normal return closes in LIFO order with nil
		local co1 = coroutine.create(function()
			local a <close> = makeGuard("a")
			local b <close> = makeGuard("b")
			coroutine.yield("mid")
			return "end1"
		end)
		local ok, val = coroutine.resume(co1)
		assert(ok and val == "mid")
		assert(#events == 0)
		ok, val = coroutine.resume(co1)
		assert(ok and val == "end1")
		assert(table.concat(events, ",") == "b:nil,a:nil")
		-- Closing a dead coroutine that exited normally returns true
		local cOk, cErr = coroutine.close(co1)
		assert(cOk == true and cErr == nil)

		-- 2. Error inside coroutine closes <close> with error object; first close returns false, err; second returns true
		events = {}
		local co2 = coroutine.create(function()
			local x <close> = makeGuard("x")
			coroutine.yield("ready")
			error("co2_fail")
		end)
		ok, val = coroutine.resume(co2)
		assert(ok and val == "ready")
		ok, val = coroutine.resume(co2)
		assert(ok == false)
		assert(string.find(val, "co2_fail", 1, true) ~= nil)
		assert(coroutine.status(co2) == "dead")
		assert(#events == 1 and string.find(events[1], "x:", 1, true) == 1)
		assert(string.find(events[1], "co2_fail", 1, true) ~= nil)

		local cOk1, cErr1 = coroutine.close(co2)
		assert(cOk1 == false)
		assert(string.find(cErr1, "co2_fail", 1, true) ~= nil)
		local cOk2, cErr2 = coroutine.close(co2)
		assert(cOk2 == true and cErr2 == nil)

		-- 3. coroutine.close on suspended coroutine closes <close> in LIFO order with nil and marks dead
		events = {}
		local co3 = coroutine.create(function()
			local p <close> = makeGuard("p")
			local q <close> = makeGuard("q")
			coroutine.yield("paused")
		end)
		ok, val = coroutine.resume(co3)
		assert(ok and val == "paused")
		assert(#events == 0)
		local cOk3, cErr3 = coroutine.close(co3)
		assert(cOk3 == true and cErr3 == nil)
		assert(coroutine.status(co3) == "dead")
		assert(table.concat(events, ",") == "q:nil,p:nil")

		-- 4. coroutine.close on suspended coroutine whose __close errors returns false, err; second close returns true
		events = {}
		local co4 = coroutine.create(function()
			local outer <close> = makeGuard("outer")
			local inner <close> = makeGuard("inner", "close_boom")
			coroutine.yield("paused4")
		end)
		ok, val = coroutine.resume(co4)
		assert(ok and val == "paused4")
		local cOk4, cErr4 = coroutine.close(co4)
		assert(cOk4 == false)
		assert(string.find(cErr4, "close_boom", 1, true) ~= nil)
		assert(coroutine.status(co4) == "dead")
		assert(#events == 2)
		assert(events[1] == "inner:nil")
		assert(string.find(events[2], "outer:", 1, true) == 1)
		assert(string.find(events[2], "close_boom", 1, true) ~= nil)
		local cOk4b, cErr4b = coroutine.close(co4)
		assert(cOk4b == true and cErr4b == nil)

		-- 5. __close error on normal return kills coroutine and reports error via resume
		local co5 = coroutine.create(function()
			local g <close> = makeGuard("g", "normal_close_err")
			return "ignored"
		end)
		local ok5, err5 = coroutine.resume(co5)
		assert(ok5 == false)
		assert(string.find(err5, "normal_close_err", 1, true) ~= nil)
		assert(coroutine.status(co5) == "dead")

		-- 6. coroutine.close on running or normal coroutine raises error
		local mainThread = coroutine.running()
		local okCloseMain, errCloseMain = pcall(coroutine.close, mainThread)
		assert(okCloseMain == false)
		assert(string.find(errCloseMain, "cannot close a running coroutine", 1, true) ~= nil)

		local co6
		co6 = coroutine.create(function()
			local okSelf, errSelf = pcall(coroutine.close, co6)
			assert(okSelf == false)
			assert(string.find(errSelf, "cannot close a running coroutine", 1, true) ~= nil)
			local okNorm, errNorm = pcall(coroutine.close, mainThread)
			assert(okNorm == false)
			assert(string.find(errNorm, "cannot close a normal coroutine", 1, true) ~= nil)
			return true
		end)
		local ok6, val6 = coroutine.resume(co6)
		assert(ok6 == true and val6 == true)

		return true
	`

	chunk, err := luascript.Compile("close.lua", []byte(source), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	res, err := instance.Eval(chunk, luascript.CallOptions{})
	require.NoError(t, err)
	got, ok := res.First().AsBool()
	require.True(t, ok)
	assert.True(t, got)
}

func TestCoroutineSharedQuotasAndCancellation(t *testing.T) {
	t.Run("cpu_limit_inside_coroutine", func(t *testing.T) {
		chunk, err := luascript.Compile("cpu.lua", []byte(`
			local co = coroutine.create(function()
				local i = 0
				while true do
					i = i + 1
				end
			end)
			coroutine.resume(co)
		`), luascript.CompileOptions{})
		require.NoError(t, err)

		instance, err := luascript.NewVM(luascript.VMOptions{
			Limits: luascript.Limits{
				MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
				MaxExecutionUnits: 5000,
				MaxMemoryBytes:    luascript.DefaultMaxMemoryBytes,
			},
		})
		require.NoError(t, err)

		res, err := instance.Eval(chunk, luascript.CallOptions{})
		require.ErrorIs(t, err, luascript.ErrExecutionLimitExceeded)
		assert.Positive(t, res.Usage.ExecutionUnits)

		// Subsequent call on same VM works cleanly (runningThread reset to mainThread)
		okChunk, err := luascript.Compile("ok.lua", []byte(`
			local _, isMain = coroutine.running()
			return isMain
		`), luascript.CompileOptions{})
		require.NoError(t, err)
		okRes, err := instance.Eval(okChunk, luascript.CallOptions{})
		require.NoError(t, err)
		isMain, ok := okRes.First().AsBool()
		require.True(t, ok)
		assert.True(t, isMain)
	})

	t.Run("memory_limit_spawning_coroutines", func(t *testing.T) {
		chunk, err := luascript.Compile("mem.lua", []byte(`
			local list = {}
			for i = 1, 10000 do
				list[i] = coroutine.create(function()
					local a, b, c, d = 1, 2, 3, 4
					coroutine.yield(a + b + c + d)
				end)
			end
			return #list
		`), luascript.CompileOptions{})
		require.NoError(t, err)

		instance, err := luascript.NewVM(luascript.VMOptions{
			Limits: luascript.Limits{
				MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
				MaxExecutionUnits: 10_000_000,
				MaxMemoryBytes:    64 * 1024,
			},
		})
		require.NoError(t, err)

		_, err = instance.Eval(chunk, luascript.CallOptions{})
		require.ErrorIs(t, err, luascript.ErrMemoryLimitExceeded)
	})

	t.Run("context_cancellation_inside_coroutine_uncatchable", func(t *testing.T) {
		chunk, err := luascript.Compile("cancel.lua", []byte(`
			local closed = false
			local co = coroutine.create(function()
				local g <close> = setmetatable({}, {
					__close = function() closed = true end,
				})
				pcall(function()
					while true do end
				end)
			end)
			pcall(coroutine.resume, co)
			return closed
		`), luascript.CompileOptions{})
		require.NoError(t, err)

		instance, err := luascript.NewVM(luascript.VMOptions{
			Limits: luascript.Limits{
				MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
				MaxExecutionUnits: 100_000_000,
				MaxMemoryBytes:    luascript.DefaultMaxMemoryBytes,
			},
		})
		require.NoError(t, err)

		sentinel := errors.New("stop coroutine")
		ctx, cancel := context.WithCancelCause(context.Background())
		go func() {
			time.Sleep(10 * time.Millisecond)
			cancel(sentinel)
		}()
		defer cancel(nil)

		res, err := instance.Eval(chunk, luascript.CallOptions{Context: ctx})
		require.ErrorIs(t, err, luascript.ErrCanceled)
		require.ErrorIs(t, err, sentinel)
		assert.Positive(t, res.Usage.ExecutionUnits)
	})
}

func TestCoroutineComposabilityWithResumableCalls(t *testing.T) {
	source := `
		return function(limit)
			local gen = coroutine.create(function(n)
				local acc = 0
				for i = 1, n do
					acc = acc + i * i
					if i % 3 == 0 then
						local bonus = coroutine.yield(acc)
						acc = acc + bonus
					end
				end
				return acc
			end)

			local total = 0
			local ok, val = coroutine.resume(gen, limit)
			while ok and coroutine.status(gen) == "suspended" do
				total = total + val
				ok, val = coroutine.resume(gen, 5)
			end
			assert(ok == true)
			return total + val
		end
	`

	chunk, err := luascript.Compile("resumable_co.lua", []byte(source), luascript.CompileOptions{})
	require.NoError(t, err)

	fullLimits := luascript.Limits{
		MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
		MaxExecutionUnits: 1_000_000,
		MaxMemoryBytes:    luascript.DefaultMaxMemoryBytes,
	}
	baseVM, err := luascript.NewVM(luascript.VMOptions{Limits: fullLimits})
	require.NoError(t, err)
	expected, err := baseVM.Call(chunk, luascript.CallOptions{}, luascript.Int(100))
	require.NoError(t, err)

	for _, sliceBudget := range []uint64{50, 137, 500} {
		sliceVM, err := luascript.NewVM(luascript.VMOptions{
			Limits: luascript.Limits{
				MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
				MaxExecutionUnits: sliceBudget,
				MaxMemoryBytes:    luascript.DefaultMaxMemoryBytes,
			},
		})
		require.NoError(t, err)

		res, suspended, err := sliceVM.StartCall(chunk, luascript.CallOptions{}, luascript.Int(100))
		require.NoError(t, err)
		require.NotNil(t, suspended, "expected suspension with sliceBudget=%d", sliceBudget)

		resumes := 0
		for {
			resumes++
			var done bool
			res, done, err = suspended.Resume(luascript.ResumeOptions{ExecutionUnits: sliceBudget})
			require.NoError(t, err)
			if done {
				break
			}
			require.Less(t, resumes, 1000)
		}
		assert.Greater(t, resumes, 1)
		assert.Equal(t, expected.Values, res.Values, "values mismatch for sliceBudget=%d", sliceBudget)
		assert.Equal(t, expected.Usage, res.Usage, "usage mismatch for sliceBudget=%d", sliceBudget)
	}
}

func TestCoroutineDiscardSuspendedMidCoroutineAndPooledIsolation(t *testing.T) {
	chunk, err := luascript.Compile("mid_co.lua", []byte(`
		local co = coroutine.create(function()
			local sum = 0
			for i = 1, 500 do
				sum = sum + i
			end
			return sum
		end)
		local ok, val = coroutine.resume(co)
		return ok, val
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.Limits{
			MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
			MaxExecutionUnits: 100,
			MaxMemoryBytes:    luascript.DefaultMaxMemoryBytes,
		},
	})
	require.NoError(t, err)

	_, suspended, err := instance.StartEval(chunk, luascript.CallOptions{})
	require.NoError(t, err)
	require.NotNil(t, suspended)
	suspended.Discard()
	assert.False(t, suspended.Active())

	// Next call on the same VM must start cleanly on mainThread with no leaked state
	require.NoError(t, instance.Reset(luascript.DefaultLimits()))
	checkChunk, err := luascript.Compile("check.lua", []byte(`
		local live = coroutine.create(function()
			coroutine.yield(1)
		end)
		coroutine.resume(live)
		-- Leave live suspended when call returns
		local cur, isMain = coroutine.running()
		return isMain, coroutine.status(cur)
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	res1, err := instance.Eval(checkChunk, luascript.CallOptions{})
	require.NoError(t, err)
	isMain1, _ := res1.Values[0].AsBool()
	status1, _ := res1.Values[1].AsString()
	assert.True(t, isMain1)
	assert.Equal(t, "running", status1)

	res2, err := instance.Eval(checkChunk, luascript.CallOptions{})
	require.NoError(t, err)
	assert.Equal(t, res1.Values, res2.Values)
}

func TestCoroutineDeterministicObjectIDsAndUnsupportedReturn(t *testing.T) {
	idChunk, err := luascript.Compile("ids.lua", []byte(`
		local c1 = coroutine.create(function() end)
		local c2 = coroutine.create(function() end)
		return tostring(c1), tostring(c2)
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	vm1, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)
	vm2, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	r1, err := vm1.Eval(idChunk, luascript.CallOptions{})
	require.NoError(t, err)
	r2, err := vm2.Eval(idChunk, luascript.CallOptions{})
	require.NoError(t, err)
	assert.Equal(t, r1.Values, r2.Values)

	retChunk, err := luascript.Compile("ret_thread.lua", []byte(`
		return coroutine.create(function() end)
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	res, err := vm1.Eval(retChunk, luascript.CallOptions{})
	require.NoError(t, err)
	assert.Equal(t, luascript.KindUnsupported, res.First().Kind())
	unsupportedType, ok := res.First().UnsupportedType()
	require.True(t, ok)
	assert.Equal(t, "thread", unsupportedType)

	strictVM, err := luascript.NewStrictVM(luascript.VMOptions{})
	require.NoError(t, err)
	_, err = strictVM.Eval(retChunk, luascript.CallOptions{})
	require.ErrorIs(t, err, luascript.ErrUnsupportedValue)
}
