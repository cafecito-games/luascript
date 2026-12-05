package luascript_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

func TestSandboxOmitsDangerousGlobalsAndFunctions(t *testing.T) {
	source := []byte(`
		local forbidden = {
			io, os, package, require, debug, golib, runtime,
			collectgarbage, dofile, loadfile, load, print, warn,
			string.dump, string.pack, string.unpack, string.packsize,
		}
		for i = 1, 17 do
			if forbidden[i] ~= nil then
				error("forbidden global present at index " .. tostring(i))
			end
		end
		return true
	`)

	chunk, err := luascript.Compile("sandbox.lua", source, luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	result, err := instance.Eval(chunk, luascript.CallOptions{})
	require.NoError(t, err)
	val, ok := result.First().AsBool()
	require.True(t, ok)
	assert.True(t, val)
}

func TestFrozenStdlibAndHostTablesCannotBeMutated(t *testing.T) {
	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	mutations := []string{
		`coroutine.create = nil`,
		`rawset(coroutine, "hacked", 1)`,
		`math.abs = function() return 0 end`,
		`table.insert = nil`,
		`string.sub = nil`,
		`utf8.len = nil`,
		`rawset(math, "hacked", 1)`,
		`setmetatable(math, {})`,
		`getmetatable("").__index = {}`,
	}

	for _, script := range mutations {
		chunk, err := luascript.Compile("mutate.lua", []byte(script), luascript.CompileOptions{})
		require.NoError(t, err)

		_, err = instance.Eval(chunk, luascript.CallOptions{})
		require.Error(t, err, "expected mutation %q to fail", script)
	}

	// Host-provided frozen table also rejects direct writes, array writes, rawset, and setmetatable.
	hostMutation := []string{
		`return function(ctx) ctx.hp = 999 end`,
		`return function(ctx) rawset(ctx, "hp", 999) end`,
		`return function(ctx) setmetatable(ctx, {}) end`,
		`return function(ctx) ctx.slots[1] = 99 end`,
	}
	for _, script := range hostMutation {
		chunk, err := luascript.Compile("hostmutate.lua", []byte(script), luascript.CompileOptions{})
		require.NoError(t, err)

		ctxVal := luascript.FrozenTable(map[string]luascript.Value{
			"hp":    luascript.Int(50),
			"slots": luascript.FrozenList([]luascript.Value{luascript.Int(1), luascript.Int(2)}),
		})
		_, err = instance.Call(chunk, luascript.CallOptions{}, ctxVal)
		require.Error(t, err, "expected host table mutation %q to fail", script)
	}
}

func TestFreshCallEnvironmentIsolatesGlobalsAcrossCalls(t *testing.T) {
	writer, err := luascript.Compile("writer.lua", []byte(`leaked = 42; return leaked`), luascript.CompileOptions{})
	require.NoError(t, err)
	reader, err := luascript.Compile("reader.lua", []byte(`return leaked`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	res1, err := instance.Eval(writer, luascript.CallOptions{})
	require.NoError(t, err)
	v1, ok := res1.First().AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(42), v1)

	res2, err := instance.Eval(reader, luascript.CallOptions{})
	require.NoError(t, err)
	assert.True(t, res2.First().IsNil(), "global from previous call leaked into fresh environment")
}

func TestExecutionAndMemoryQuotasEnforced(t *testing.T) {
	instance, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.Limits{
			MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
			MaxExecutionUnits: 5_000,
			MaxMemoryBytes:    64 * 1024,
		},
	})
	require.NoError(t, err)

	cpuCases := []struct {
		name   string
		source string
	}{
		{
			name:   "infinite loop",
			source: `while true do end`,
		},
		{
			name:   "catastrophic pattern backtracking",
			source: `return string.find(string.rep("a", 25), "a*a*a*a*a*a*b")`,
		},
		{
			name:   "host explicit charge",
			source: `for i = 1, 100 do charge() end`,
		},
	}

	for _, testCase := range cpuCases {
		t.Run("cpu/"+testCase.name, func(t *testing.T) {
			chunk, compileErr := luascript.Compile(testCase.name, []byte(testCase.source), luascript.CompileOptions{})
			require.NoError(t, compileErr)

			_, evalErr := instance.Eval(chunk, luascript.CallOptions{
				Globals: map[string]luascript.Value{
					"charge": luascript.Func("charge", func(call *luascript.HostCall) ([]luascript.Value, error) {
						call.ChargeExecution(200)
						return nil, nil
					}),
				},
			})
			require.ErrorIs(t, evalErr, luascript.ErrExecutionLimitExceeded)
		})
	}

	memCases := []struct {
		name   string
		source string
	}{
		{
			name:   "string doubling",
			source: `local s = "aaaa"; while true do s = s .. s end`,
		},
		{
			name:   "string.rep huge allocation",
			source: `return string.rep("x", 1000000)`,
		},
		{
			name:   "table allocation loop",
			source: `local t = {}; for i = 1, 10000 do t[i] = {i, i+1, i+2, i+3} end`,
		},
	}

	for _, testCase := range memCases {
		t.Run("mem/"+testCase.name, func(t *testing.T) {
			chunk, compileErr := luascript.Compile(testCase.name, []byte(testCase.source), luascript.CompileOptions{})
			require.NoError(t, compileErr)

			_, evalErr := instance.Eval(chunk, luascript.CallOptions{})
			require.ErrorIs(t, evalErr, luascript.ErrMemoryLimitExceeded)
		})
	}
}

func TestHardenedStdlibEdgeCasesDoNotPanic(t *testing.T) {
	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	errorScripts := []string{
		`return string.format("%")`,
		`return string.format("%d%", 1)`,
		`return string.format("%p", {})`,
		`return error("boom")`,
	}

	for _, script := range errorScripts {
		chunk, err := luascript.Compile("edge.lua", []byte(script), luascript.CompileOptions{})
		require.NoError(t, err)

		_, err = instance.Eval(chunk, luascript.CallOptions{})
		require.Error(t, err, "expected error for %q", script)
	}

	// Empty position backreference must not slice out of bounds.
	chunk, err := luascript.Compile("capture.lua", []byte(`return string.match("a", "()%1")`), luascript.CompileOptions{})
	require.NoError(t, err)
	result, err := instance.Eval(chunk, luascript.CallOptions{})
	require.NoError(t, err)
	assert.True(t, result.First().IsNil())
}

func TestGlobalEnvHasNoMetatableAndSupportsRemovalWithoutLeakingBaseEnv(t *testing.T) {
	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	// Per Lua 5.5, _G has no metatable and directly holds stdlib globals.
	metaChunk, err := luascript.Compile("env_meta.lua", []byte(`
		assert(getmetatable(_G) == nil, "expected _G metatable to be nil")
		assert(rawget(_G, "math") == math, "expected math to live directly in _G")
		assert(rawget(_G, "_G") == _G, "expected _G._G == _G")
		return true
	`), luascript.CompileOptions{})
	require.NoError(t, err)
	res, err := instance.Eval(metaChunk, luascript.CallOptions{})
	require.NoError(t, err)
	okVal, ok := res.First().AsBool()
	require.True(t, ok)
	assert.True(t, okVal)

	// Clearing _G or stdlib globals in Lua yields nil instead of falling back to BaseEnv.
	clearInLuaChunk, err := luascript.Compile("clear_lua.lua", []byte(`
		_G = nil
		math = nil
		pcall = nil
		return _G == nil, math == nil, pcall == nil
	`), luascript.CompileOptions{})
	require.NoError(t, err)
	res, err = instance.Eval(clearInLuaChunk, luascript.CallOptions{})
	require.NoError(t, err)
	require.Len(t, res.Values, 3)
	for i, val := range res.Values {
		b, isBool := val.AsBool()
		require.True(t, isBool, "value %d should be bool", i)
		assert.True(t, b, "value %d should be true", i)
	}

	// Next call still gets a clean fresh environment with all stdlib globals intact.
	checkRestoredChunk, err := luascript.Compile("restored.lua", []byte(`
		return _G ~= nil, math ~= nil, pcall ~= nil
	`), luascript.CompileOptions{})
	require.NoError(t, err)
	res, err = instance.Eval(checkRestoredChunk, luascript.CallOptions{})
	require.NoError(t, err)
	require.Len(t, res.Values, 3)
	for i, val := range res.Values {
		b, isBool := val.AsBool()
		require.True(t, isBool)
		assert.True(t, b, "restored global %d should be non-nil", i)
	}

	// Removing _G, math, and pcall via CallOptions.Globals yields nil and never leaks BaseEnv.
	removeViaHostChunk, err := luascript.Compile("remove_host.lua", []byte(`
		return _G == nil, math == nil, pcall == nil, string ~= nil
	`), luascript.CompileOptions{})
	require.NoError(t, err)
	res, err = instance.Eval(removeViaHostChunk, luascript.CallOptions{
		Globals: map[string]luascript.Value{
			"_G":    luascript.Nil(),
			"math":  luascript.Nil(),
			"pcall": luascript.Nil(),
		},
	})
	require.NoError(t, err)
	require.Len(t, res.Values, 4)
	for i, val := range res.Values {
		b, isBool := val.AsBool()
		require.True(t, isBool)
		assert.True(t, b, "host-removed check %d should be true", i)
	}
}
