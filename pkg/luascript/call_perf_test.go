package luascript_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

func TestGlobalEnvReuseIsolationAndDeterminism(t *testing.T) {
	snapshotChunk, err := luascript.Compile("env_snapshot.lua", []byte(`
		local keys = {}
		for k, v in pairs(_G) do
			keys[#keys + 1] = tostring(k) .. "=" .. type(v)
		end
		return table.concat(keys, ","), _G._G == _G, getmetatable(_G) == nil, math.abs(-7)
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	freshVM, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
	require.NoError(t, err)
	baseline, err := freshVM.Eval(snapshotChunk, luascript.CallOptions{})
	require.NoError(t, err)
	require.Len(t, baseline.Values, 4)

	reusedVM, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
	require.NoError(t, err)

	// Read-only calls across the reused VM must match a fresh VM in values, order, and usage.
	for range 5 {
		res, evalErr := reusedVM.Eval(snapshotChunk, luascript.CallOptions{})
		require.NoError(t, evalErr)
		assert.Equal(t, baseline.Values, res.Values)
		assert.Equal(t, baseline.Usage, res.Usage)
	}

	// Exercise every mutation mechanism against _G and verify full isolation afterwards.
	mutators := []struct {
		name      string
		source    string
		expectErr bool
	}{
		{
			name:   "assign_new_global",
			source: `leaked_var = "secret"; return leaked_var`,
		},
		{
			name:   "delete_stdlib_and_G",
			source: `math = nil; pairs = nil; _G = nil; return math == nil and _G == nil`,
		},
		{
			name:   "rawset_global",
			source: `rawset(_G, "raw_key", 123); return raw_key`,
		},
		{
			name:   "array_part_on_G",
			source: `_G[1] = "one"; _G[2] = "two"; _G[3] = "three"; return _G[2]`,
		},
		{
			name: "grow_G_hash_table",
			source: `
				for i = 1, 80 do
					_G["extra_" .. tostring(i)] = i
				end
				return _G.extra_80
			`,
		},
		{
			name:   "setmetatable_on_G",
			source: `setmetatable(_G, {__index = function() return "from_meta" end}); return missing_key`,
		},
		{
			name:   "use_G_as_metatable",
			source: `local t = setmetatable({}, _G); return t.nonexistent_field == nil`,
		},
		{
			name:      "error_with_G",
			source:    `leaked_before_err = 99; error(_G)`,
			expectErr: true,
		},
		{
			name:      "error_with_closure",
			source:    `error(function() return math.abs(-1) end)`,
			expectErr: true,
		},
	}

	for _, testCase := range mutators {
		t.Run(testCase.name, func(t *testing.T) {
			mutChunk, compileErr := luascript.Compile(testCase.name+".lua", []byte(testCase.source), luascript.CompileOptions{})
			require.NoError(t, compileErr)

			_, evalErr := reusedVM.Eval(mutChunk, luascript.CallOptions{})
			if testCase.expectErr {
				require.Error(t, evalErr)
			} else {
				require.NoError(t, evalErr)
			}

			// Subsequent read-only snapshot must match baseline byte-for-byte in values and Usage.
			after, afterErr := reusedVM.Eval(snapshotChunk, luascript.CallOptions{})
			require.NoError(t, afterErr)
			assert.Equal(t, baseline.Values, after.Values)
			assert.Equal(t, baseline.Usage, after.Usage)
		})
	}

	// Verify using _G as a metatable in call 1 does not alter metered CPU in call 2 (metaAbsent reset).
	metaUseChunk, err := luascript.Compile("g_as_meta.lua", []byte(`
		local t = setmetatable({}, _G)
		return t.does_not_exist == nil
	`), luascript.CompileOptions{})
	require.NoError(t, err)
	metaRes1, err := reusedVM.Eval(metaUseChunk, luascript.CallOptions{})
	require.NoError(t, err)
	metaRes2, err := reusedVM.Eval(metaUseChunk, luascript.CallOptions{})
	require.NoError(t, err)
	assert.Equal(t, metaRes1.Usage, metaRes2.Usage)
}

func TestGlobalEnvReuseTightQuotasAndModules(t *testing.T) {
	chunk, err := luascript.Compile("abs.lua", []byte(`return math.abs(-42)`), luascript.CompileOptions{})
	require.NoError(t, err)

	// CPU limit smaller than base env setup cost must terminate with ErrExecutionLimitExceeded.
	tightCPUVM, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.Limits{
			MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
			MaxExecutionUnits: 5,
			MaxMemoryBytes:    luascript.DefaultMaxMemoryBytes,
		},
	})
	require.NoError(t, err)
	cpuRes, cpuErr := tightCPUVM.Eval(chunk, luascript.CallOptions{})
	require.ErrorIs(t, cpuErr, luascript.ErrExecutionLimitExceeded)
	assert.Equal(t, uint64(5), cpuRes.Usage.ExecutionUnits)

	// Memory limit smaller than base env table cost must terminate with ErrMemoryLimitExceeded.
	tightMemVM, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.Limits{
			MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
			MaxExecutionUnits: luascript.DefaultMaxExecutionUnits,
			MaxMemoryBytes:    256,
		},
	})
	require.NoError(t, err)
	memRes, memErr := tightMemVM.Eval(chunk, luascript.CallOptions{})
	require.ErrorIs(t, memErr, luascript.ErrMemoryLimitExceeded)
	assert.LessOrEqual(t, memRes.Usage.MemoryBytes, uint64(256))

	// Module loader isolates _ENV across calls while sharing _ENV with required modules within a call.
	helperChunk, err := luascript.Compile("helper.lua", []byte(`
		shared_from_module = (shared_from_module or 0) + 1
		return { value = math.abs(-9), count = shared_from_module }
	`), luascript.CompileOptions{})
	require.NoError(t, err)
	mainChunk, err := luascript.Compile("main.lua", []byte(`
		local h = require("helper")
		return h.value, h.count, shared_from_module
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	modVM, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.DefaultLimits(),
		ModuleLoader: func(name string) (*luascript.Chunk, error) {
			if name == "helper" {
				return helperChunk, nil
			}
			return nil, fmt.Errorf("unknown module %s", name)
		},
	})
	require.NoError(t, err)

	for range 3 {
		res, evalErr := modVM.Eval(mainChunk, luascript.CallOptions{})
		require.NoError(t, evalErr)
		require.Len(t, res.Values, 3)
		assert.Equal(t, luascript.Int(9), res.Values[0])
		assert.Equal(t, luascript.Int(1), res.Values[1])
		assert.Equal(t, luascript.Int(1), res.Values[2])
	}
}

func TestCallOptionsResultBuffer(t *testing.T) {
	multiChunk, err := luascript.Compile("multi.lua", []byte(`
		return function(x)
			return x + 1, x * 2
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	emptyChunk, err := luascript.Compile("empty.lua", []byte(`return function() end`), luascript.CompileOptions{})
	require.NoError(t, err)

	strictBadChunk, err := luascript.Compile("strict_bad.lua", []byte(`
		return function()
			return "ok", function() end
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
	require.NoError(t, err)

	// Default CallOptions{} returns detached slices across calls.
	det1, err := instance.Call(multiChunk, luascript.CallOptions{}, luascript.Int(5))
	require.NoError(t, err)
	det2, err := instance.Call(multiChunk, luascript.CallOptions{}, luascript.Int(10))
	require.NoError(t, err)
	assert.Equal(t, []luascript.Value{luascript.Int(6), luascript.Int(10)}, det1.Values)
	assert.Equal(t, []luascript.Value{luascript.Int(11), luascript.Int(20)}, det2.Values)

	// Caller-provided buffer with sufficient capacity is reused and reports identical Usage.
	var buffer [4]luascript.Value
	buffered, err := instance.Call(multiChunk, luascript.CallOptions{ResultBuffer: buffer[:0]}, luascript.Int(5))
	require.NoError(t, err)
	assert.Equal(t, det1.Values, buffered.Values)
	assert.Equal(t, det1.Usage, buffered.Usage)
	assert.Same(t, &buffer[0], &buffered.Values[0])

	// Caller-provided buffer with insufficient capacity falls back to allocating a new slice.
	var smallBuffer [1]luascript.Value
	fallback, err := instance.Call(multiChunk, luascript.CallOptions{ResultBuffer: smallBuffer[:0]}, luascript.Int(5))
	require.NoError(t, err)
	assert.Equal(t, det1.Values, fallback.Values)
	assert.Equal(t, det1.Usage, fallback.Usage)
	assert.NotSame(t, &smallBuffer[0], &fallback.Values[0])

	// Zero return values produces nil Values even with ResultBuffer set.
	emptyRes, err := instance.Call(emptyChunk, luascript.CallOptions{ResultBuffer: buffer[:0]})
	require.NoError(t, err)
	assert.Nil(t, emptyRes.Values)

	// Decode failure clears already-written slots in ResultBuffer.
	strictVM, err := luascript.NewStrictVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
	require.NoError(t, err)
	var errorBuffer [2]luascript.Value
	_, strictErr := strictVM.Call(strictBadChunk, luascript.CallOptions{ResultBuffer: errorBuffer[:0]})
	require.Error(t, strictErr)
	assert.True(t, errorBuffer[0].IsNil())
	assert.True(t, errorBuffer[1].IsNil())

	// Resumable execution with ResultBuffer writes into the buffer upon completion.
	loopChunk, err := luascript.Compile("resume_buf.lua", []byte(`
		local total = 0
		for i = 1, 120 do
			total = total + i
		end
		return total
	`), luascript.CompileOptions{})
	require.NoError(t, err)
	limits := luascript.DefaultLimits()
	limits.MaxExecutionUnits = 80
	resumeVM, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
	require.NoError(t, err)

	var resumeBuffer [2]luascript.Value
	_, suspended, err := resumeVM.StartEval(loopChunk, luascript.CallOptions{ResultBuffer: resumeBuffer[:0]})
	require.NoError(t, err)
	require.NotNil(t, suspended)
	var finalRes luascript.EvalResult
	for {
		res, done, resumeErr := suspended.Resume(luascript.ResumeOptions{ExecutionUnits: 80})
		require.NoError(t, resumeErr)
		if done {
			finalRes = res
			break
		}
	}
	require.Len(t, finalRes.Values, 1)
	assert.Equal(t, luascript.Int(7260), finalRes.Values[0])
	assert.Same(t, &resumeBuffer[0], &finalRes.Values[0])
}

func TestZeroAllocTrivialAndGlobalCallWithResultBuffer(t *testing.T) {
	zeroGlobalChunk, err := luascript.Compile("zero_global.lua", []byte(`
		return function(x)
			return x + 1
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	globalChunk, err := luascript.Compile("uses_math.lua", []byte(`
		return function(x)
			return math.abs(x)
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
	require.NoError(t, err)

	var resultBuffer [1]luascript.Value
	args := [1]luascript.Value{luascript.Int(-41)}

	// Warm up pooled runtime structures.
	res, err := instance.Call(zeroGlobalChunk, luascript.CallOptions{ResultBuffer: resultBuffer[:0]}, args[:]...)
	require.NoError(t, err)
	assert.Equal(t, luascript.Int(-40), res.First())

	zeroAllocs := testing.AllocsPerRun(50, func() {
		callRes, callErr := instance.Call(zeroGlobalChunk, luascript.CallOptions{ResultBuffer: resultBuffer[:0]}, args[:]...)
		if callErr != nil || callRes.First() != luascript.Int(-40) {
			t.Fatalf("unexpected result: %v, %v", callRes.First(), callErr)
		}
	})
	assert.Zero(t, zeroAllocs, "zero-global Call with ResultBuffer should allocate 0 objects")

	// Warm up global-using chunk.
	res, err = instance.Call(globalChunk, luascript.CallOptions{ResultBuffer: resultBuffer[:0]}, args[:]...)
	require.NoError(t, err)
	assert.Equal(t, luascript.Int(41), res.First())

	globalAllocs := testing.AllocsPerRun(50, func() {
		callRes, callErr := instance.Call(globalChunk, luascript.CallOptions{ResultBuffer: resultBuffer[:0]}, args[:]...)
		if callErr != nil || callRes.First() != luascript.Int(41) {
			t.Fatalf("unexpected result: %v, %v", callRes.First(), callErr)
		}
	})
	assert.Zero(t, globalAllocs, "global-using Call with ResultBuffer should allocate 0 objects")
}
