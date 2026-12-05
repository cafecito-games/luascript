package luascript_test

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

func TestDeterministicReplayAcrossIndependentVMs(t *testing.T) {
	source := []byte(`
		return function(ctx, args)
			local t1 = {name = "alpha"}
			local t2 = {name = "beta"}
			local refMap = {}
			refMap[t1] = 10
			refMap[t2] = 20

			local parts = {}
			for k, v in pairs(refMap) do
				parts[#parts + 1] = tostring(k) .. "=" .. tostring(v)
			end

			local ctxKeys = {}
			for k, v in pairs(ctx) do
				ctxKeys[#ctxKeys + 1] = k .. ":" .. tostring(v)
			end

			local scores = {args.c, args.a, args.b}
			table.sort(scores)

			return table.concat(parts, ";") .. "|" .. table.concat(ctxKeys, ",") .. "|" .. table.concat(scores, "-")
		end
	`)

	chunk, err := luascript.Compile("replay.lua", source, luascript.CompileOptions{})
	require.NoError(t, err)

	runOnce := func() (string, luascript.Usage) {
		instance, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
		require.NoError(t, err)

		ctxVal := luascript.FrozenTable(map[string]luascript.Value{
			"z_tick":  luascript.Int(42),
			"a_hp":    luascript.Int(75),
			"m_range": luascript.Int(5),
		})
		argsVal := luascript.FrozenTable(map[string]luascript.Value{
			"a": luascript.Int(3),
			"b": luascript.Int(1),
			"c": luascript.Int(2),
		})

		result, err := instance.Call(chunk, luascript.CallOptions{}, ctxVal, argsVal)
		require.NoError(t, err)
		out, ok := result.First().AsString()
		require.True(t, ok)
		return out, result.Usage
	}

	expectedOut, expectedUsage := runOnce()
	for range 25 {
		gotOut, gotUsage := runOnce()
		assert.Equal(t, expectedOut, gotOut)
		assert.Equal(t, expectedUsage, gotUsage)
	}
}

func TestConcurrentSharedChunkExecutionAcrossVMs(t *testing.T) {
	source := []byte(`
		return function(ctx, args)
			local total = 0
			for i = 1, args.steps do
				total = total + (i * ctx.factor)
			end
			return total
		end
	`)

	chunk, err := luascript.Compile("concurrent.lua", source, luascript.CompileOptions{})
	require.NoError(t, err)

	const workers = 8
	const iterations = 50
	var waitGroup sync.WaitGroup
	waitGroup.Add(workers)

	for workerID := range workers {
		go func(factor int64) {
			defer waitGroup.Done()
			instance, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
			if !assert.NoError(t, err) {
				return
			}

			ctxVal := luascript.FrozenTable(map[string]luascript.Value{
				"factor": luascript.Int(factor),
			})
			argsVal := luascript.FrozenTable(map[string]luascript.Value{
				"steps": luascript.Int(20),
			})
			want := int64(210) * factor

			for range iterations {
				result, callErr := instance.Call(chunk, luascript.CallOptions{}, ctxVal, argsVal)
				if !assert.NoError(t, callErr) {
					return
				}
				got, ok := result.First().AsInt()
				if !assert.True(t, ok) {
					return
				}
				assert.Equal(t, want, got)
			}
		}(int64(workerID + 1))
	}

	waitGroup.Wait()
}

func TestRandomSeedReplayAndPooledVMIsolation(t *testing.T) {
	polluteChunk, err := luascript.Compile("pollute.lua", []byte(`
		math.randomseed(999999, 123456)
		local sum = 0
		for _ = 1, 50 do
			sum = sum + math.random(1, 100)
		end
		return sum
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	drawChunk, err := luascript.Compile("draw.lua", []byte(`
		return function(count)
			local rolls = {}
			for i = 1, count do
				rolls[i] = math.random(1, 1000)
			end
			return rolls, math.random(0)
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	freshVM, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
	require.NoError(t, err)

	// Default seed (0) is reported in EvalResult and replays identically.
	defaultRes, err := freshVM.Call(drawChunk, luascript.CallOptions{}, luascript.Int(5))
	require.NoError(t, err)
	assert.Equal(t, uint64(0), defaultRes.RandomSeed)

	// Explicit seed is reported in EvalResult and produces a distinct sequence.
	seededRes, err := freshVM.Call(drawChunk, luascript.CallOptions{RandomSeed: 42}, luascript.Int(5))
	require.NoError(t, err)
	assert.Equal(t, uint64(42), seededRes.RandomSeed)
	assert.NotEqual(t, defaultRes.Values, seededRes.Values)

	// Pooled VM: polluting math.randomseed in one call never leaks to the next call.
	pooledVM, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
	require.NoError(t, err)

	_, err = pooledVM.Eval(polluteChunk, luascript.CallOptions{RandomSeed: 1234})
	require.NoError(t, err)

	replayedDefault, err := pooledVM.Call(drawChunk, luascript.CallOptions{RandomSeed: defaultRes.RandomSeed}, luascript.Int(5))
	require.NoError(t, err)
	assert.Equal(t, defaultRes.Values, replayedDefault.Values)
	assert.Equal(t, defaultRes.Usage, replayedDefault.Usage)

	_, err = pooledVM.Eval(polluteChunk, luascript.CallOptions{})
	require.NoError(t, err)

	replayedSeeded, err := pooledVM.Call(drawChunk, luascript.CallOptions{RandomSeed: seededRes.RandomSeed}, luascript.Int(5))
	require.NoError(t, err)
	assert.Equal(t, seededRes.Values, replayedSeeded.Values)
	assert.Equal(t, seededRes.Usage, replayedSeeded.Usage)
}

func TestResumableDeterministicReplayMatchesUninterruptedRun(t *testing.T) {
	source := []byte(`
		local phase1Sum = 0
		for i = 1, 25 do
			phase1Sum = phase1Sum + i
		end

		local function makeAccumulator(base)
			local running = base
			return function(delta)
				running = running + delta
				return running
			end
		end

		return function(ctx, count)
			local closeLog = {}
			local function makeCloser(tag)
				return setmetatable({}, {
					__close = function()
						closeLog[#closeLog + 1] = tag
					end,
				})
			end

			local acc = makeAccumulator(phase1Sum)
			local items = {}
			local total = 0
			do
				local outer <close> = makeCloser("outer")
				for i = 1, count do
					local ok, value = pcall(function()
						if i % 7 == 0 then
							error("skip-" .. tostring(i))
						end
						local roll = math.random(1, 100)
						return acc(i + roll) + hostStep(i)
					end)
					if ok then
						total = total + value
						items[#items + 1] = {id = i, v = value}
					end
				end
			end

			local summary = {}
			for i = 1, #items do
				summary[i] = tostring(items[i].id) .. ":" .. tostring(items[i].v)
			end
			return total, table.concat(summary, ","), table.concat(closeLog, ";"), ctx.label
		end
	`)

	chunk, err := luascript.Compile("resumable_replay.lua", source, luascript.CompileOptions{})
	require.NoError(t, err)

	hostStep := luascript.Func("hostStep", func(call *luascript.HostCall) ([]luascript.Value, error) {
		n, _ := call.Arg(0).AsInt()
		call.ChargeExecution(3)
		return []luascript.Value{luascript.Int(n * 2)}, nil
	})
	callOpts := luascript.CallOptions{
		Globals: map[string]luascript.Value{
			"hostStep": hostStep,
		},
		RandomSeed: 20261205,
	}
	ctxArg := luascript.FrozenTable(map[string]luascript.Value{
		"label": luascript.String("replay-ok"),
	})

	baselineLimits := luascript.DefaultLimits()
	baselineLimits.MaxExecutionUnits = 100_000
	baselineVM, err := luascript.NewVM(luascript.VMOptions{Limits: baselineLimits})
	require.NoError(t, err)

	baselineResult, err := baselineVM.Call(chunk, callOpts, ctxArg, luascript.Int(30))
	require.NoError(t, err)
	require.Greater(t, baselineResult.Usage.ExecutionUnits, uint64(1000))

	for _, sliceBudget := range []uint64{50, 137, 500, 1000} {
		sliceLimits := baselineLimits
		sliceLimits.MaxExecutionUnits = sliceBudget
		resumableVM, vmErr := luascript.NewVM(luascript.VMOptions{Limits: sliceLimits})
		require.NoError(t, vmErr)

		result, suspended, startErr := resumableVM.StartCall(chunk, callOpts, ctxArg, luascript.Int(30))
		require.NoError(t, startErr)
		require.NotNil(t, suspended, "expected suspension for slice budget %d", sliceBudget)

		resumptions := 0
		for suspended.Active() {
			var done bool
			result, done, err = suspended.Resume(luascript.ResumeOptions{ExecutionUnits: sliceBudget})
			require.NoError(t, err)
			resumptions++
			if done {
				break
			}
		}

		assert.Greater(t, resumptions, 1, "expected multiple resumptions for slice budget %d", sliceBudget)
		assert.False(t, suspended.Active())
		assert.Equal(t, baselineResult.Values, result.Values, "values mismatch for slice budget %d", sliceBudget)
		assert.Equal(t, baselineResult.Usage, result.Usage, "usage mismatch for slice budget %d", sliceBudget)
		assert.Equal(t, baselineResult.RandomSeed, result.RandomSeed, "seed mismatch for slice budget %d", sliceBudget)
	}
}
