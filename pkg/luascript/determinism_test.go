package luascript_test

import (
	"fmt"
	"math"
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

func TestRandomOutputConsistentForZeroAndNonzeroSeeds(t *testing.T) {
	chunk, err := luascript.Compile("random_seq.lua", []byte(`
		return function()
			local parts = {}
			for i = 1, 4 do
				parts[#parts + 1] = string.format("%.17g", math.random())
			end
			for i = 1, 4 do
				parts[#parts + 1] = tostring(math.random(0))
			end
			for i = 1, 4 do
				parts[#parts + 1] = tostring(math.random(1, 1000))
			end
			return table.concat(parts, ",")
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	seeds := []uint64{0, 1, 42, 20261205, math.MaxUint64}
	firstVM, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
	require.NoError(t, err)
	secondVM, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
	require.NoError(t, err)

	seenOutputs := make(map[string]uint64, len(seeds))
	for _, seed := range seeds {
		require.NoError(t, firstVM.Reset(luascript.DefaultLimits()))
		firstRes, callErr := firstVM.Call(chunk, luascript.CallOptions{RandomSeed: seed})
		require.NoError(t, callErr)
		firstOut, ok := firstRes.First().AsString()
		require.True(t, ok)

		// Each distinct seed produces a distinct sequence.
		if priorSeed, duplicate := seenOutputs[firstOut]; duplicate {
			t.Fatalf("seed %d produced same sequence as seed %d: %s", seed, priorSeed, firstOut)
		}
		seenOutputs[firstOut] = seed

		// Independent VM replays identically for both zero and nonzero seeds.
		secondRes, callErr := secondVM.Call(chunk, luascript.CallOptions{RandomSeed: seed})
		require.NoError(t, callErr)
		secondOut, ok := secondRes.First().AsString()
		require.True(t, ok)
		assert.Equal(t, firstOut, secondOut, "seed %d must replay identically across VMs", seed)
		assert.Equal(t, firstRes.Usage, secondRes.Usage, "seed %d usage must match across VMs", seed)
	}
}

func TestResetSequencesProduceIdenticalCallOutput(t *testing.T) {
	polluteChunk, err := luascript.Compile("pollute_rng.lua", []byte(`
		math.randomseed(777777, 888888)
		for _ = 1, 20 do
			math.random()
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	drawChunk, err := luascript.Compile("draw_after_reset.lua", []byte(`
		return function()
			return math.random(0), math.random(1, 10000), math.random()
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	limits := luascript.DefaultLimits()
	for _, seed := range []uint64{0, 42, 99999} {
		singleResetVM, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
		require.NoError(t, err)
		_, err = singleResetVM.Eval(polluteChunk, luascript.CallOptions{RandomSeed: 12345})
		require.NoError(t, err)
		require.NoError(t, singleResetVM.Reset(limits))
		singleRes, err := singleResetVM.Call(drawChunk, luascript.CallOptions{RandomSeed: seed})
		require.NoError(t, err)

		doubleResetVM, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
		require.NoError(t, err)
		_, err = doubleResetVM.Eval(polluteChunk, luascript.CallOptions{RandomSeed: 12345})
		require.NoError(t, err)
		require.NoError(t, doubleResetVM.Reset(limits))
		require.NoError(t, doubleResetVM.Reset(limits))
		doubleRes, err := doubleResetVM.Call(drawChunk, luascript.CallOptions{RandomSeed: seed})
		require.NoError(t, err)

		assert.Equal(t, singleRes.Values, doubleRes.Values, "Reset->Reset->Call must match Reset->Call for seed %d", seed)
		assert.Equal(t, singleRes.Usage, doubleRes.Usage, "Reset->Reset->Call usage must match Reset->Call for seed %d", seed)
		assert.Equal(t, singleRes.RandomSeed, doubleRes.RandomSeed, "Reset->Reset->Call seed must match Reset->Call for seed %d", seed)
	}
}

func TestFrozenTableKeyOrderAndNestedObjectIDsAcrossSizes(t *testing.T) {
	chunk, err := luascript.Compile("frozen_order.lua", []byte(`
		return function(tbl)
			local parts = {}
			for k, v in pairs(tbl) do
				parts[#parts + 1] = k .. "=" .. tostring(v) .. ":" .. tostring(v.idx)
			end
			return table.concat(parts, ";")
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	for _, fieldCount := range []int{1, 7, 8, 9, 16, 17, 64} {
		t.Run(fmt.Sprintf("fields_%d", fieldCount), func(t *testing.T) {
			fields := make(map[string]luascript.Value, fieldCount)
			for index := range fieldCount {
				key := fmt.Sprintf("field_%02d", fieldCount-1-index)
				fields[key] = luascript.Table(map[string]luascript.Value{
					"idx": luascript.Int(int64(index)),
				})
			}

			instance, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
			require.NoError(t, err)

			// Mutable Table sorts keys with slices.Sort; FrozenTable must produce
			// the exact same key iteration order and nested table object IDs.
			mutableRes, err := instance.Call(chunk, luascript.CallOptions{}, luascript.Table(fields))
			require.NoError(t, err)
			mutableOut, ok := mutableRes.First().AsString()
			require.True(t, ok)

			for range 10 {
				frozenRes, callErr := instance.Call(chunk, luascript.CallOptions{}, luascript.FrozenTable(fields))
				require.NoError(t, callErr)
				frozenOut, ok := frozenRes.First().AsString()
				require.True(t, ok)
				assert.Equal(t, mutableOut, frozenOut, "FrozenTable key order and nested object IDs must match sorted Table")
			}
		})
	}
}
