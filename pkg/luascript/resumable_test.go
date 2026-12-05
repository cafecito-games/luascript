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

func TestStartEvalCompletesWithinBudget(t *testing.T) {
	chunk, err := luascript.Compile("quick.lua", []byte(`return 21 * 2`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
	require.NoError(t, err)

	result, suspended, err := instance.StartEval(chunk, luascript.CallOptions{})
	require.NoError(t, err)
	assert.Nil(t, suspended)
	val, ok := result.First().AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(42), val)
	assert.Positive(t, result.Usage.ExecutionUnits)
}

func TestStartEvalSuspendsAndResumes(t *testing.T) {
	chunk, err := luascript.Compile("sum.lua", []byte(`
		local total = 0
		for i = 1, 200 do
			total = total + i
		end
		return total
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	limits := luascript.DefaultLimits()
	limits.MaxExecutionUnits = 100
	instance, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
	require.NoError(t, err)

	initial, suspended, err := instance.StartEval(chunk, luascript.CallOptions{})
	require.NoError(t, err)
	require.NotNil(t, suspended)
	assert.True(t, suspended.Active())
	assert.Equal(t, initial.Usage, suspended.Usage())
	assert.GreaterOrEqual(t, initial.Usage.ExecutionUnits, uint64(100))

	prevUnits := initial.Usage.ExecutionUnits
	slices := 0
	var finalResult luascript.EvalResult
	for {
		res, done, resumeErr := suspended.Resume(luascript.ResumeOptions{})
		require.NoError(t, resumeErr)
		slices++
		assert.Greater(t, res.Usage.ExecutionUnits, prevUnits)
		prevUnits = res.Usage.ExecutionUnits
		if done {
			finalResult = res
			break
		}
		assert.True(t, suspended.Active())
		assert.Equal(t, res.Usage, suspended.Usage())
	}

	assert.Greater(t, slices, 1)
	assert.False(t, suspended.Active())
	assert.Equal(t, finalResult.Usage, suspended.Usage())

	total, ok := finalResult.First().AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(20100), total)

	// Resuming a completed handle returns ErrSuspendedClosed.
	_, done, err := suspended.Resume(luascript.ResumeOptions{})
	assert.True(t, done)
	require.ErrorIs(t, err, luascript.ErrSuspendedClosed)
}

func TestStartCallSuspendsInBothChunkAndFunctionPhases(t *testing.T) {
	chunk, err := luascript.Compile("two_phase.lua", []byte(`
		local initSum = 0
		for i = 1, 80 do
			initSum = initSum + i
		end
		return function(mult)
			local work = 0
			for i = 1, 80 do
				work = work + i * mult
			end
			return initSum, work
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	limits := luascript.DefaultLimits()
	limits.MaxExecutionUnits = 80
	instance, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
	require.NoError(t, err)

	_, suspended, err := instance.StartCall(chunk, luascript.CallOptions{}, luascript.Int(3))
	require.NoError(t, err)
	require.NotNil(t, suspended)

	var finalResult luascript.EvalResult
	resumes := 0
	for {
		res, done, resumeErr := suspended.Resume(luascript.ResumeOptions{ExecutionUnits: 80})
		require.NoError(t, resumeErr)
		resumes++
		if done {
			finalResult = res
			break
		}
	}

	assert.Greater(t, resumes, 2)
	require.Len(t, finalResult.Values, 2)
	first, ok := finalResult.Values[0].AsInt()
	require.True(t, ok)
	second, ok := finalResult.Values[1].AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(3240), first)
	assert.Equal(t, int64(9720), second)
}

func TestStartCallNotCallableAfterPhase1Suspend(t *testing.T) {
	chunk, err := luascript.Compile("not_callable.lua", []byte(`
		local total = 0
		for i = 1, 80 do
			total = total + i
		end
		return total
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	limits := luascript.DefaultLimits()
	limits.MaxExecutionUnits = 80
	instance, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
	require.NoError(t, err)

	_, suspended, err := instance.StartCall(chunk, luascript.CallOptions{})
	require.NoError(t, err)
	require.NotNil(t, suspended)

	var finalErr error
	for {
		_, done, resumeErr := suspended.Resume(luascript.ResumeOptions{ExecutionUnits: 80})
		if done {
			finalErr = resumeErr
			break
		}
		require.NoError(t, resumeErr)
	}

	require.ErrorIs(t, finalErr, luascript.ErrNotCallable)
	assert.False(t, suspended.Active())

	// VM is unpinned and usable again.
	okChunk, err := luascript.Compile("ok.lua", []byte(`return 7`), luascript.CompileOptions{})
	require.NoError(t, err)
	res, err := instance.Eval(okChunk, luascript.CallOptions{})
	require.NoError(t, err)
	v, ok := res.First().AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(7), v)
}

func TestResumableEnvIsolationAndVMPinning(t *testing.T) {
	mutateChunk, err := luascript.Compile("mutate.lua", []byte(`
		leakedGlobal = "from-suspended"
		local total = injected
		for i = 1, 100 do
			total = total + i
		end
		return total, leakedGlobal
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	checkChunk, err := luascript.Compile("check.lua", []byte(`
		return leakedGlobal == nil, injected == nil
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	limits := luascript.DefaultLimits()
	limits.MaxExecutionUnits = 80
	instance, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
	require.NoError(t, err)

	_, suspended, err := instance.StartEval(mutateChunk, luascript.CallOptions{
		Globals: map[string]luascript.Value{
			"injected": luascript.Int(1000),
		},
	})
	require.NoError(t, err)
	require.NotNil(t, suspended)

	// While suspended, all VM entry points reject with ErrVMSuspended.
	_, err = instance.Eval(checkChunk, luascript.CallOptions{})
	require.ErrorIs(t, err, luascript.ErrVMSuspended)
	_, err = instance.Call(checkChunk, luascript.CallOptions{})
	require.ErrorIs(t, err, luascript.ErrVMSuspended)
	_, _, err = instance.StartEval(checkChunk, luascript.CallOptions{})
	require.ErrorIs(t, err, luascript.ErrVMSuspended)
	_, _, err = instance.StartCall(checkChunk, luascript.CallOptions{})
	require.ErrorIs(t, err, luascript.ErrVMSuspended)

	// Complete the suspended call and verify _ENV survived across slices.
	var completed luascript.EvalResult
	for {
		res, done, resumeErr := suspended.Resume(luascript.ResumeOptions{ExecutionUnits: 80})
		require.NoError(t, resumeErr)
		if done {
			completed = res
			break
		}
	}
	sum, ok := completed.Values[0].AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(6050), sum)
	tag, ok := completed.Values[1].AsString()
	require.True(t, ok)
	assert.Equal(t, "from-suspended", tag)

	// Next call on the pooled VM sees a clean _ENV.
	nextRes, err := instance.Eval(checkChunk, luascript.CallOptions{})
	require.NoError(t, err)
	require.Len(t, nextRes.Values, 2)
	b0, ok := nextRes.Values[0].AsBool()
	require.True(t, ok)
	b1, ok := nextRes.Values[1].AsBool()
	require.True(t, ok)
	assert.True(t, b0)
	assert.True(t, b1)
}

func TestResumableDiscardAndReset(t *testing.T) {
	loopChunk, err := luascript.Compile("loop.lua", []byte(`
		leaked = true
		local n = 0
		while true do
			n = n + 1
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	checkChunk, err := luascript.Compile("check.lua", []byte(`return leaked == nil`), luascript.CompileOptions{})
	require.NoError(t, err)

	limits := luascript.DefaultLimits()
	limits.MaxExecutionUnits = 80
	instance, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
	require.NoError(t, err)

	// Discard releases the VM and invalidates the handle.
	_, suspended, err := instance.StartEval(loopChunk, luascript.CallOptions{})
	require.NoError(t, err)
	require.NotNil(t, suspended)
	assert.True(t, suspended.Active())

	suspended.Discard()
	assert.False(t, suspended.Active())
	suspended.Discard() // safe to call repeatedly

	_, done, err := suspended.Resume(luascript.ResumeOptions{})
	assert.True(t, done)
	require.ErrorIs(t, err, luascript.ErrSuspendedClosed)

	res, err := instance.Eval(checkChunk, luascript.CallOptions{})
	require.NoError(t, err)
	clean, ok := res.First().AsBool()
	require.True(t, ok)
	assert.True(t, clean)

	// VM.Reset also discards an active suspended handle and applies new limits.
	_, suspended2, err := instance.StartEval(loopChunk, luascript.CallOptions{})
	require.NoError(t, err)
	require.NotNil(t, suspended2)
	assert.True(t, suspended2.Active())

	newLimits := luascript.DefaultLimits()
	newLimits.MaxExecutionUnits = 5000
	require.NoError(t, instance.Reset(newLimits))
	assert.False(t, suspended2.Active())

	_, done, err = suspended2.Resume(luascript.ResumeOptions{})
	assert.True(t, done)
	require.ErrorIs(t, err, luascript.ErrSuspendedClosed)

	res, err = instance.Eval(checkChunk, luascript.CallOptions{})
	require.NoError(t, err)
	clean, ok = res.First().AsBool()
	require.True(t, ok)
	assert.True(t, clean)

	// Nil handle safety.
	var nilHandle *luascript.Suspended
	assert.False(t, nilHandle.Active())
	assert.Equal(t, luascript.Usage{}, nilHandle.Usage())
	nilHandle.Discard()
	_, done, err = nilHandle.Resume(luascript.ResumeOptions{})
	assert.True(t, done)
	require.ErrorIs(t, err, luascript.ErrSuspendedClosed)
}

func TestResumableProtectedCallAndXpcall(t *testing.T) {
	chunk, err := luascript.Compile("pcall_resume.lua", []byte(`
		local ok1, err1 = pcall(function()
			local s = 0
			for i = 1, 100 do
				s = s + i
			end
			error("boom-" .. tostring(s))
		end)

		local ok2, err2 = xpcall(function()
			local s = 0
			for i = 1, 100 do
				s = s + i
			end
			error("xboom")
		end, function(msg)
			return "handled:" .. tostring(msg)
		end)

		return ok1, err1, ok2, err2
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	limits := luascript.DefaultLimits()
	limits.MaxExecutionUnits = 80
	instance, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
	require.NoError(t, err)

	_, suspended, err := instance.StartEval(chunk, luascript.CallOptions{})
	require.NoError(t, err)
	require.NotNil(t, suspended)

	var finalResult luascript.EvalResult
	for {
		res, done, resumeErr := suspended.Resume(luascript.ResumeOptions{ExecutionUnits: 80})
		require.NoError(t, resumeErr)
		if done {
			finalResult = res
			break
		}
	}

	require.Len(t, finalResult.Values, 4)
	ok1, _ := finalResult.Values[0].AsBool()
	err1, _ := finalResult.Values[1].AsString()
	ok2, _ := finalResult.Values[2].AsBool()
	err2, _ := finalResult.Values[3].AsString()
	assert.False(t, ok1)
	assert.Contains(t, err1, "boom-5050")
	assert.False(t, ok2)
	assert.Contains(t, err2, "handled:")
	assert.Contains(t, err2, "xboom")
}

func TestResumableToBeClosedVariables(t *testing.T) {
	t.Run("runs __close on normal completion after resume", func(t *testing.T) {
		var events []string
		record := luascript.Func("record", func(call *luascript.HostCall) ([]luascript.Value, error) {
			msg, _ := call.Arg(0).AsString()
			events = append(events, msg)
			return nil, nil
		})

		chunk, err := luascript.Compile("tbc_ok.lua", []byte(`
			do
				local r <close> = setmetatable({}, {
					__close = function(_, err)
						record("closed:" .. tostring(err))
					end,
				})
				local s = 0
				for i = 1, 120 do
					s = s + i
				end
				record("work:" .. tostring(s))
			end
			return true
		`), luascript.CompileOptions{})
		require.NoError(t, err)

		limits := luascript.DefaultLimits()
		limits.MaxExecutionUnits = 80
		instance, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
		require.NoError(t, err)

		_, suspended, err := instance.StartEval(chunk, luascript.CallOptions{
			Globals: map[string]luascript.Value{"record": record},
		})
		require.NoError(t, err)
		require.NotNil(t, suspended)

		for {
			_, done, resumeErr := suspended.Resume(luascript.ResumeOptions{ExecutionUnits: 80})
			require.NoError(t, resumeErr)
			if done {
				break
			}
		}
		assert.Equal(t, []string{"work:7260", "closed:nil"}, events)
	})

	t.Run("runs __close on error after resume", func(t *testing.T) {
		var events []string
		record := luascript.Func("record", func(call *luascript.HostCall) ([]luascript.Value, error) {
			msg, _ := call.Arg(0).AsString()
			events = append(events, msg)
			return nil, nil
		})

		chunk, err := luascript.Compile("tbc_err.lua", []byte(`
			local r <close> = setmetatable({}, {
				__close = function(_, err)
					record("closed:" .. tostring(err))
				end,
			})
			local s = 0
			for i = 1, 120 do
				s = s + i
			end
			error("fail-after-resume")
		`), luascript.CompileOptions{})
		require.NoError(t, err)

		limits := luascript.DefaultLimits()
		limits.MaxExecutionUnits = 80
		instance, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
		require.NoError(t, err)

		_, suspended, err := instance.StartEval(chunk, luascript.CallOptions{
			Globals: map[string]luascript.Value{"record": record},
		})
		require.NoError(t, err)
		require.NotNil(t, suspended)

		var finalErr error
		for {
			_, done, resumeErr := suspended.Resume(luascript.ResumeOptions{ExecutionUnits: 80})
			if done {
				finalErr = resumeErr
				break
			}
			require.NoError(t, resumeErr)
		}
		var runtimeErr *luascript.RuntimeError
		require.ErrorAs(t, finalErr, &runtimeErr)
		assert.Contains(t, runtimeErr.Message, "fail-after-resume")
		require.Len(t, events, 1)
		assert.Contains(t, events[0], "closed:")
		assert.Contains(t, events[0], "fail-after-resume")
	})

	t.Run("does not run __close on Discard or Reset", func(t *testing.T) {
		closedCount := 0
		record := luascript.Func("record", func(_ *luascript.HostCall) ([]luascript.Value, error) {
			closedCount++
			return nil, nil
		})

		chunk, err := luascript.Compile("tbc_discard.lua", []byte(`
			local r <close> = setmetatable({}, {
				__close = function()
					record()
				end,
			})
			while true do end
		`), luascript.CompileOptions{})
		require.NoError(t, err)

		limits := luascript.DefaultLimits()
		limits.MaxExecutionUnits = 80
		instance, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
		require.NoError(t, err)

		_, suspended, err := instance.StartEval(chunk, luascript.CallOptions{
			Globals: map[string]luascript.Value{"record": record},
		})
		require.NoError(t, err)
		require.NotNil(t, suspended)

		suspended.Discard()
		assert.Equal(t, 0, closedCount)

		_, suspended2, err := instance.StartEval(chunk, luascript.CallOptions{
			Globals: map[string]luascript.Value{"record": record},
		})
		require.NoError(t, err)
		require.NotNil(t, suspended2)

		require.NoError(t, instance.Reset(luascript.Limits{}))
		assert.Equal(t, 0, closedCount)
	})
}

func TestResumableMemoryLimitIsCumulative(t *testing.T) {
	chunk, err := luascript.Compile("mem_leak.lua", []byte(`
		local bag = {}
		for i = 1, 10000 do
			bag[i] = {a = i, b = i + 1, c = "payload-" .. tostring(i)}
		end
		return #bag
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	limits := luascript.DefaultLimits()
	limits.MaxExecutionUnits = 150
	limits.MaxMemoryBytes = 64 * 1024
	instance, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
	require.NoError(t, err)

	_, suspended, err := instance.StartEval(chunk, luascript.CallOptions{})
	require.NoError(t, err)
	require.NotNil(t, suspended)

	var finalErr error
	var finalResult luascript.EvalResult
	slices := 0
	for {
		res, done, resumeErr := suspended.Resume(luascript.ResumeOptions{ExecutionUnits: 150})
		slices++
		if done {
			finalResult = res
			finalErr = resumeErr
			break
		}
		require.NoError(t, resumeErr)
		require.Less(t, slices, 1000, "memory limit must trigger across resumptions")
	}

	assert.Greater(t, slices, 1)
	require.ErrorIs(t, finalErr, luascript.ErrMemoryLimitExceeded)
	assert.False(t, suspended.Active())
	assert.Positive(t, finalResult.Usage.MemoryBytes)
}

func TestResumableContextCancellation(t *testing.T) {
	t.Run("already canceled context on Resume", func(t *testing.T) {
		chunk, err := luascript.Compile("cancel_pre.lua", []byte(`
			local n = 0
			while true do
				n = n + 1
			end
		`), luascript.CompileOptions{})
		require.NoError(t, err)

		limits := luascript.DefaultLimits()
		limits.MaxExecutionUnits = 80
		instance, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
		require.NoError(t, err)

		initial, suspended, err := instance.StartEval(chunk, luascript.CallOptions{})
		require.NoError(t, err)
		require.NotNil(t, suspended)

		sentinel := errors.New("tick aborted")
		ctx, cancel := context.WithCancelCause(context.Background())
		cancel(sentinel)

		res, done, err := suspended.Resume(luascript.ResumeOptions{Context: ctx})
		assert.True(t, done)
		require.ErrorIs(t, err, luascript.ErrCanceled)
		require.ErrorIs(t, err, sentinel)
		assert.False(t, suspended.Active())
		assert.Equal(t, initial.Usage, res.Usage)
	})

	t.Run("timeout during resumed slice", func(t *testing.T) {
		chunk, err := luascript.Compile("cancel_mid.lua", []byte(`
			local n = 0
			while true do
				n = n + 1
			end
		`), luascript.CompileOptions{})
		require.NoError(t, err)

		limits := luascript.DefaultLimits()
		limits.MaxExecutionUnits = 80
		instance, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
		require.NoError(t, err)

		_, suspended, err := instance.StartEval(chunk, luascript.CallOptions{})
		require.NoError(t, err)
		require.NotNil(t, suspended)

		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
		defer cancel()

		res, done, err := suspended.Resume(luascript.ResumeOptions{
			Context:        ctx,
			ExecutionUnits: 100_000_000,
		})
		assert.True(t, done)
		require.ErrorIs(t, err, luascript.ErrCanceled)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.False(t, suspended.Active())
		assert.Greater(t, res.Usage.ExecutionUnits, uint64(80))
	})
}

func TestResumableHostCallRenew(t *testing.T) {
	renewCalls := 0
	renewFn := luascript.Func("renew", func(call *luascript.HostCall) ([]luascript.Value, error) {
		renewCalls++
		call.Renew()
		return nil, nil
	})

	chunk, err := luascript.Compile("renew_resumable.lua", []byte(`
		local total = 0
		for round = 1, 3 do
			for i = 1, 50 do
				total = total + i
			end
			renew()
		end
		return total
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	limits := luascript.DefaultLimits()
	limits.MaxExecutionUnits = 80
	instance, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
	require.NoError(t, err)

	_, suspended, err := instance.StartEval(chunk, luascript.CallOptions{
		Globals: map[string]luascript.Value{"renew": renewFn},
	})
	require.NoError(t, err)
	require.NotNil(t, suspended)

	var finalResult luascript.EvalResult
	for {
		res, done, resumeErr := suspended.Resume(luascript.ResumeOptions{ExecutionUnits: 80})
		require.NoError(t, resumeErr)
		if done {
			finalResult = res
			break
		}
	}

	assert.Equal(t, 3, renewCalls)
	val, ok := finalResult.First().AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(3825), val)
	assert.Greater(t, finalResult.Usage.ExecutionUnits, uint64(300))
}

func TestResumableUnsuspensibleGoFrameBoundedOverrun(t *testing.T) {
	chunk, err := luascript.Compile("gsub_hang.lua", []byte(`
		return string.gsub("a", "a", function()
			while true do end
		end)
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	limits := luascript.DefaultLimits()
	limits.MaxExecutionUnits = 200
	instance, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
	require.NoError(t, err)

	result, suspended, err := instance.StartEval(chunk, luascript.CallOptions{})
	assert.Nil(t, suspended)
	require.ErrorIs(t, err, luascript.ErrExecutionLimitExceeded)
	assert.Positive(t, result.Usage.ExecutionUnits)
	assert.LessOrEqual(t, result.Usage.ExecutionUnits, uint64(400))

	// VM is unpinned and usable after terminal overrun failure.
	okChunk, err := luascript.Compile("after_overrun.lua", []byte(`return "ok"`), luascript.CompileOptions{})
	require.NoError(t, err)
	okRes, err := instance.Eval(okChunk, luascript.CallOptions{})
	require.NoError(t, err)
	s, ok := okRes.First().AsString()
	require.True(t, ok)
	assert.Equal(t, "ok", s)
}

func TestResumableRequireModuleCacheAcrossSlices(t *testing.T) {
	modChunk, err := luascript.Compile("counter.lua", []byte(`
		local count = 0
		return {
			inc = function()
				count = count + 1
				return count
			end,
		}
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	mainChunk, err := luascript.Compile("main.lua", []byte(`
		local c1 = require("counter")
		local a = c1.inc()
		local s = 0
		for i = 1, 100 do
			s = s + i
		end
		local c2 = require("counter")
		local b = c2.inc()
		return a, b, s
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	limits := luascript.DefaultLimits()
	limits.MaxExecutionUnits = 100
	instance, err := luascript.NewVM(luascript.VMOptions{
		Limits: limits,
		ModuleLoader: func(name string) (*luascript.Chunk, error) {
			if name == "counter" {
				return modChunk, nil
			}
			return nil, errors.New("not found")
		},
	})
	require.NoError(t, err)

	_, suspended, err := instance.StartEval(mainChunk, luascript.CallOptions{})
	require.NoError(t, err)
	require.NotNil(t, suspended)

	var finalResult luascript.EvalResult
	for {
		res, done, resumeErr := suspended.Resume(luascript.ResumeOptions{ExecutionUnits: 100})
		require.NoError(t, resumeErr)
		if done {
			finalResult = res
			break
		}
	}

	require.Len(t, finalResult.Values, 3)
	a, _ := finalResult.Values[0].AsInt()
	b, _ := finalResult.Values[1].AsInt()
	s, _ := finalResult.Values[2].AsInt()
	assert.Equal(t, int64(1), a)
	assert.Equal(t, int64(2), b)
	assert.Equal(t, int64(5050), s)
}
