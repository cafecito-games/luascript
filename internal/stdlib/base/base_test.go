package base_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	rt "github.com/cafecito-games/luascript/internal/runtime"
	"github.com/cafecito-games/luascript/internal/stdlib/base"
	"github.com/cafecito-games/luascript/pkg/luascript"
)

func evalLua(t *testing.T, source string) luascript.EvalResult {
	t.Helper()
	chunk, err := luascript.Compile("base_test.lua", []byte(source), luascript.CompileOptions{})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	result, err := vm.Eval(chunk, luascript.CallOptions{})
	require.NoError(t, err)
	return result
}

func evalLuaError(t *testing.T, source string) error {
	t.Helper()
	chunk, err := luascript.Compile("base_test.lua", []byte(source), luascript.CompileOptions{})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	_, err = vm.Eval(chunk, luascript.CallOptions{})
	require.Error(t, err)
	return err
}

func TestXpcallRejectsNilHandler(t *testing.T) {
	err := evalLuaError(t, `return xpcall(function() return 1 end, nil)`)
	assert.Contains(t, err.Error(), "#2 must be a callable")

	err = evalLuaError(t, `return xpcall(function() error("boom") end, nil)`)
	assert.Contains(t, err.Error(), "#2 must be a callable")

	err = evalLuaError(t, `return xpcall(function() return 1 end, 123)`)
	assert.Contains(t, err.Error(), "#2 must be a callable")

	result := evalLua(t, `
		local ok, message = xpcall(function() error("boom", 0) end, function(err)
			return "handled:" .. tostring(err)
		end)
		assert(ok == false)
		assert(message == "handled:boom")
		return true
	`)
	ok, valid := result.First().AsBool()
	require.True(t, valid)
	assert.True(t, ok)
}

func TestErrorNilAndLevels(t *testing.T) {
	result := evalLua(t, `
		assert(select("#", pcall(error)) == 2)
		local ok, err = pcall(error, nil)
		assert(ok == false)
		assert(err == "<no error object>")

		ok, err = pcall(error)
		assert(ok == false)
		assert(err == "<no error object>")

		ok, err = pcall(function() error(nil) end)
		assert(ok == false)
		assert(err == "<no error object>")

		ok, err = pcall(function() error(false) end)
		assert(ok == false)
		assert(err == false)

		ok, err = xpcall(function() error(nil) end, function(e)
			return e == nil
		end)
		assert(ok == false)
		assert(err == true)

		ok, err = xpcall(function() error("boom") end, function()
			return nil
		end)
		assert(ok == false)
		assert(err == "<no error object>")

		-- Explicit nil level defaults to level 1 (attaches file:line context).
		ok, err = pcall(function() error("boom", nil) end)
		assert(ok == false)
		assert(type(err) == "string")
		assert(string.find(err, "base_test.lua:", 1, true) ~= nil)
		assert(string.find(err, "boom", 1, true) ~= nil)

		-- Level 0 and negative levels must not attach file:line context.
		ok, err = pcall(error, "plain", 0)
		assert(ok == false)
		assert(err == "plain")

		ok, err = pcall(error, "negative", -1)
		assert(ok == false)
		assert(err == "negative")

		ok, err = pcall(error, "deep-negative", -100)
		assert(ok == false)
		assert(err == "deep-negative")
		return true
	`)
	ok, valid := result.First().AsBool()
	require.True(t, valid)
	assert.True(t, ok)
}

func TestPairsReturnsFourValues(t *testing.T) {
	result := evalLua(t, `
		local items = {a = 1}
		assert(select("#", pairs(items)) == 4)
		local iter, state, initial, closer = pairs(items)
		assert(iter == next and state == items and initial == nil and closer == nil)

		-- __pairs returning fewer than 4 values is padded to 4 values.
		local shortObj = setmetatable({}, {
			__pairs = function(self)
				return next, self
			end,
		})
		assert(select("#", pairs(shortObj)) == 4)
		local sIter, sState, sInit, sClose = pairs(shortObj)
		assert(sIter == next and sState == shortObj and sInit == nil and sClose == nil)

		-- __pairs returning 5 values is truncated to 4 values.
		local closed = false
		local closerObj = setmetatable({}, {
			__close = function() closed = true end,
		})
		local longObj = setmetatable({x = 10}, {
			__pairs = function(self)
				return next, self, nil, closerObj, "extra"
			end,
		})
		assert(select("#", pairs(longObj)) == 4)
		local lIter, lState, lInit, lClose = pairs(longObj)
		assert(lIter == next and lState == longObj and lInit == nil and lClose == closerObj)

		-- Verify generic for invokes the 4th to-be-closed value from __pairs.
		local seen = 0
		for _, v in pairs(longObj) do
			seen = seen + v
		end
		assert(seen == 10 and closed == true)

		-- Nested pairs through a callable-table __pairs must not accumulate
		-- __call resolution depth across separate calls.
		local nestedMeta
		local callablePairs = setmetatable({}, {
			__call = function(_, self)
				if self.depth == 0 then
					return next, { done = 7 }, nil, nil
				end
				return pairs(setmetatable({ depth = self.depth - 1 }, nestedMeta))
			end,
		})
		nestedMeta = { __pairs = callablePairs }
		local nestedSum = 0
		for _, v in pairs(setmetatable({ depth = 20 }, nestedMeta)) do
			nestedSum = nestedSum + v
		end
		assert(nestedSum == 7)
		return true
	`)
	ok, valid := result.First().AsBool()
	require.True(t, valid)
	assert.True(t, ok)

	// Deep tail delegation through __pairs (> 1000 hops) must not overflow the stack.
	chunk, err := luascript.Compile("pairs_tail.lua", []byte(`
		local remaining = 1100
		local proxy
		proxy = setmetatable({}, {
			__pairs = function(self)
				if remaining == 0 then
					return next, { 7 }
				end
				remaining = remaining - 1
				return pairs(self)
			end,
		})
		assert(select("#", pairs(proxy)) == 4)
		remaining = 1100
		local total = 0
		for _, v in pairs(proxy) do
			total = total + v
		end
		return total
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.Limits{
			MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
			MaxExecutionUnits: 1_000_000,
			MaxMemoryBytes:    16 << 20,
		},
	})
	require.NoError(t, err)

	tailResult, err := vm.Eval(chunk, luascript.CallOptions{})
	require.NoError(t, err)
	total, okInt := tailResult.First().AsInt()
	require.True(t, okInt)
	assert.Equal(t, int64(7), total)

	// Repeated pairs calls whose __pairs returns fewer than 4 values must not
	// leak memory charges for unused normalizer result slots.
	leakChunk, err := luascript.Compile("pairs_mem.lua", []byte(`
		local shortProxy = setmetatable({}, {
			__pairs = function(self)
				return next, self
			end,
		})
		for i = 1, 2000 do
			pairs(shortProxy)
		end
		return true
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	tightVM, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.Limits{
			MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
			MaxExecutionUnits: 500_000,
			MaxMemoryBytes:    16 * 1024,
		},
	})
	require.NoError(t, err)

	leakResult, err := tightVM.Eval(leakChunk, luascript.CallOptions{})
	require.NoError(t, err)
	leakOK, okBool := leakResult.First().AsBool()
	require.True(t, okBool)
	assert.True(t, leakOK)

	// Deep non-tail delegation through __pairs (> 1000 hops) must stay in the
	// Lua continuation loop without hitting the Go continuation depth limit.
	nonTailChunk, err := luascript.Compile("pairs_nontail.lua", []byte(`
		local remaining = 1100
		local proxy
		proxy = setmetatable({}, {
			__pairs = function(self)
				if remaining == 0 then
					return next, { 7 }
				end
				remaining = remaining - 1
				local iter, state = pairs(self)
				return iter, state
			end,
		})
		local _, state = pairs(proxy)
		return state[1]
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	nonTailResult, err := vm.Eval(nonTailChunk, luascript.CallOptions{})
	require.NoError(t, err)
	nonTailVal, okNonTail := nonTailResult.First().AsInt()
	require.True(t, okNonTail)
	assert.Equal(t, int64(7), nonTailVal)

	// Uncaught errors inside __pairs must retain the failing Lua frame in the traceback.
	traceErr := evalLuaError(t, `
		local proxy = setmetatable({}, {
			__pairs = function()
				local missing = nil
				return missing.field
			end,
		})
		return pairs(proxy)
	`)
	assert.Contains(t, traceErr.Error(), "base_test.lua:5")

	// Repeated caught failures in __pairs resolution must release the normalizer charge.
	failChunk, err := luascript.Compile("pairs_fail_mem.lua", []byte(`
		local badProxy = setmetatable({}, { __pairs = false })
		for i = 1, 400 do
			local ok = pcall(pairs, badProxy)
			assert(ok == false)
		end
		return true
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	failVM, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.Limits{
			MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
			MaxExecutionUnits: 100_000,
			MaxMemoryBytes:    131_072,
		},
	})
	require.NoError(t, err)

	failResult, err := failVM.Eval(failChunk, luascript.CallOptions{})
	require.NoError(t, err)
	failOK, okFailBool := failResult.First().AsBool()
	require.True(t, okFailBool)
	assert.True(t, failOK)

	// xpcall message handler still runs on errors thrown inside __pairs.
	xpcallResult := evalLua(t, `
		local throwingProxy = setmetatable({}, {
			__pairs = function()
				return error("boom", 0)
			end,
		})
		local xok, xmsg = xpcall(function() return pairs(throwingProxy) end, function(e)
			return "caught:" .. tostring(e)
		end)
		assert(xok == false and xmsg == "caught:boom")
		return true
	`)
	xpcallOK, okXpcallBool := xpcallResult.First().AsBool()
	require.True(t, okXpcallBool)
	assert.True(t, xpcallOK)
}

func TestTonumberOptionalNilAndASCIIWhitespace(t *testing.T) {
	result := evalLua(t, `
		assert(tonumber("123", nil) == 123)
		assert(tonumber("  \t\n\r\f\v 123 \t\n\r\f\v ", nil) == 123)
		assert(tonumber("  \t\n\r\f\v FF \t\n\r\f\v ", 16) == 255)
		assert(tonumber(42, nil) == 42)
		assert(tonumber("-101", 2) == -5)
		assert(tonumber("+z", 36) == 35)

		-- Unicode whitespace must not be trimmed in either mode.
		local nbsp = "\xC2\xA0"
		local emSpace = "\xE2\x80\x83"
		assert(tonumber(nbsp .. "123") == nil)
		assert(tonumber("123" .. nbsp) == nil)
		assert(tonumber(nbsp .. "123", nil) == nil)
		assert(tonumber(emSpace .. "123") == nil)
		assert(tonumber(nbsp .. "FF", 16) == nil)
		assert(tonumber("FF" .. nbsp, 16) == nil)
		assert(tonumber(emSpace .. "FF", 16) == nil)

		assert(tonumber("   ") == nil)
		assert(tonumber("   ", 10) == nil)
		assert(tonumber("+", 10) == nil)
		assert(tonumber("-", 10) == nil)
		return true
	`)
	ok, valid := result.First().AsBool()
	require.True(t, valid)
	assert.True(t, ok)

	err := evalLuaError(t, `return tonumber("123", 1)`)
	assert.Contains(t, err.Error(), "#2 out of range")
	err = evalLuaError(t, `return tonumber("123", 37)`)
	assert.Contains(t, err.Error(), "#2 out of range")
	err = evalLuaError(t, `return tonumber(123, 10)`)
	assert.Contains(t, err.Error(), "#1 must be a string")
}

func TestPairsNormalizerCannotBypassMemoryQuota(t *testing.T) {
	chunk, err := luascript.Compile("pairs_bypass.lua", []byte(`
		local emptyPairs = setmetatable({}, {
			__pairs = function() end,
		})
		local chunks = {}
		for round = 1, 30 do
			for i = 1, 200 do
				pairs(emptyPairs)
			end
			chunks[round] = string.rep("a", 2048)
		end
		return #chunks
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.Limits{
			MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
			MaxExecutionUnits: 2_000_000,
			MaxMemoryBytes:    32 * 1024,
		},
	})
	require.NoError(t, err)

	_, err = vm.Eval(chunk, luascript.CallOptions{})
	require.ErrorIs(t, err, luascript.ErrMemoryLimitExceeded)
}

func TestNextSparseTableChargesCPU(t *testing.T) {
	chunk, err := luascript.Compile("next_sparse.lua", []byte(`
		local tbl = {}
		for i = 1, 2000 do
			tbl[i] = i
		end
		for i = 1, 1999 do
			tbl[i] = nil
		end
		local count = 0
		for i = 1, 200 do
			local k = next(tbl)
			if k == 2000 then
				count = count + 1
			end
		end
		return count
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.Limits{
			MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
			MaxExecutionUnits: 30_000,
			MaxMemoryBytes:    1 << 20,
		},
	})
	require.NoError(t, err)

	_, err = vm.Eval(chunk, luascript.CallOptions{})
	require.ErrorIs(t, err, luascript.ErrExecutionLimitExceeded)
}

func TestBaseStringToNumberAndVarargCPUQuota(t *testing.T) {
	padded := strings.Repeat(" ", 64*500) + "1"

	conversionScripts := []string{
		`return function(s) return select(s, "a", "b") end`,
		`return function(s) return pcall(error, "boom", s) end`,
		`return function(s) local iter, st = ipairs({"a", "b"}); return iter(st, s) end`,
	}
	for _, source := range conversionScripts {
		chunk, err := luascript.Compile("conv.lua", []byte(source), luascript.CompileOptions{})
		require.NoError(t, err)

		vm, err := luascript.NewVM(luascript.VMOptions{
			Limits: luascript.Limits{
				MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
				MaxExecutionUnits: 200,
				MaxMemoryBytes:    1 << 20,
			},
		})
		require.NoError(t, err)

		_, err = vm.Call(chunk, luascript.CallOptions{}, luascript.String(padded))
		require.ErrorIs(t, err, luascript.ErrExecutionLimitExceeded, "expected CPU quota exceeded for %s", source)
	}

	varargScripts := []string{
		`local function forward(...)
			for i = 1, 100 do
				select(1, ...)
			end
		end
		local items = {}
		for i = 1, 200 do items[i] = i end
		forward(table.unpack(items))`,
		`local function forward(...)
			for i = 1, 100 do
				assert(true, ...)
			end
		end
		local items = {}
		for i = 1, 200 do items[i] = i end
		forward(table.unpack(items))`,
	}
	for _, source := range varargScripts {
		chunk, err := luascript.Compile("vararg.lua", []byte(source), luascript.CompileOptions{})
		require.NoError(t, err)

		vm, err := luascript.NewVM(luascript.VMOptions{
			Limits: luascript.Limits{
				MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
				MaxExecutionUnits: 5_000,
				MaxMemoryBytes:    1 << 20,
			},
		})
		require.NoError(t, err)

		_, err = vm.Eval(chunk, luascript.CallOptions{})
		require.ErrorIs(t, err, luascript.ErrExecutionLimitExceeded, "expected CPU quota exceeded for %s", source)
	}
}

func TestToStringLargeNameRespectsMemoryQuotaAndBaseEnvID(t *testing.T) {
	// _G has a non-zero object ID (created via r.NewTable).
	idResult := evalLua(t, `
		local s = tostring(_G)
		assert(string.find(s, "^table: 0x") ~= nil)
		assert(s ~= "table: 0x0", "expected non-zero object ID, got " .. s)
		return true
	`)
	okID, validID := idResult.First().AsBool()
	require.True(t, validID)
	assert.True(t, okID)

	// Large __name must hit memory quota via tight lower-bound pre-charging.
	chunk, err := luascript.Compile("large_name.lua", []byte(`
		local name = string.rep("x", 18000)
		local obj = setmetatable({}, { __name = name })
		return tostring(obj)
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.Limits{
			MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
			MaxExecutionUnits: 500_000,
			MaxMemoryBytes:    32 * 1024,
		},
	})
	require.NoError(t, err)

	_, err = vm.Eval(chunk, luascript.CallOptions{})
	require.ErrorIs(t, err, luascript.ErrMemoryLimitExceeded)

	// Named table whose formatted output fits in remaining quota must not be
	// rejected by over-reservation.
	runtime := rt.New(nil)
	namedTable := runtime.NewTable()
	meta := runtime.NewTable()
	meta.Set(rt.StringValue("__name"), rt.StringValue("table"))
	namedTable.SetMetatable(meta)
	expected, _ := rt.TableValue(namedTable).ToString()

	runtime.PushContext(rt.RuntimeContextDef{
		HardLimits: rt.RuntimeResources{
			Cpu:    1000,
			Memory: uint64(len(expected) + 1),
		},
	})
	got, toStrErr := base.ToString(runtime.MainThread(), rt.TableValue(namedTable))
	runtime.PopContext()
	require.NoError(t, toStrErr)
	assert.Equal(t, expected, got)
}

func TestAssertMessageContext(t *testing.T) {
	result := evalLua(t, `
		-- Default and explicit string messages attach file:line context (Lua 5.5 luaB_assert -> luaB_error).
		local ok, err = pcall(function() assert(false) end)
		assert(ok == false)
		assert(type(err) == "string")
		assert(string.find(err, "base_test.lua:", 1, true) ~= nil)
		assert(string.find(err, "assertion failed!", 1, true) ~= nil)

		ok, err = pcall(function() assert(false, "boom") end)
		assert(ok == false)
		assert(type(err) == "string")
		assert(string.find(err, "base_test.lua:", 1, true) ~= nil)
		assert(string.find(err, "boom", 1, true) ~= nil)

		-- Non-string error objects are preserved verbatim (nil becomes "<no error object>" in Lua 5.5).
		ok, err = pcall(function() assert(false, nil) end)
		assert(ok == false and err == "<no error object>")

		ok, err = pcall(function() assert(false, 42) end)
		assert(ok == false and err == 42)

		local sentinel = { reason = "custom" }
		ok, err = pcall(function() assert(false, sentinel) end)
		assert(ok == false and err == sentinel)

		-- Truthy assert returns all arguments.
		local a, b, c = assert("ok", 1, 2)
		assert(a == "ok" and b == 1 and c == 2)
		return true
	`)
	ok, valid := result.First().AsBool()
	require.True(t, valid)
	assert.True(t, ok)
}

func TestToStringNumericMetamethod(t *testing.T) {
	result := evalLua(t, `
		local intObj = setmetatable({}, { __tostring = function() return 5 end })
		local floatObj = setmetatable({}, { __tostring = function() return 5.5 end })
		assert(tostring(intObj) == "5")
		assert(tostring(floatObj) == "5.5")
		assert(string.format("%s", intObj) == "5")
		assert(string.format("%s", floatObj) == "5.5")

		local badObj = setmetatable({}, { __tostring = function() return {} end })
		local ok, err = pcall(tostring, badObj)
		assert(ok == false)
		assert(string.find(err, "'__tostring' must return a string", 1, true) ~= nil)

		local okFmt, errFmt = pcall(string.format, "%s", badObj)
		assert(okFmt == false)
		assert(string.find(errFmt, "'__tostring' must return a string", 1, true) ~= nil)
		return true
	`)
	ok, valid := result.First().AsBool()
	require.True(t, valid)
	assert.True(t, ok)
}

func TestSelectHashPrefix(t *testing.T) {
	result := evalLua(t, `
		assert(select("#", 1, 2) == 2)
		assert(select("#x", 1, 2) == 2)
		assert(select("#anything") == 0)

		local ok, err = pcall(select, "x", 1)
		assert(ok == false)
		assert(string.find(err, "#1 must be an integer or '#'", 1, true) ~= nil)
		return true
	`)
	ok, valid := result.First().AsBool()
	require.True(t, valid)
	assert.True(t, ok)
}
