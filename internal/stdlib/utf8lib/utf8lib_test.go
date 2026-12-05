package utf8lib_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

func evalLua(t *testing.T, source string, limits ...luascript.Limits) (luascript.EvalResult, error) {
	t.Helper()
	var opts luascript.VMOptions
	if len(limits) > 0 {
		opts.Limits = limits[0]
	}
	vm, err := luascript.NewVM(opts)
	require.NoError(t, err)
	chunk, err := luascript.Compile("test.lua", []byte(source), luascript.CompileOptions{})
	require.NoError(t, err)
	return vm.Eval(chunk, luascript.CallOptions{})
}

func TestUTF8OffsetEdgeCases(t *testing.T) {
	script := `
		-- Leading continuation byte with n=0 must reject initial continuation byte.
		local ok1, err1 = pcall(utf8.offset, "\x80", 0, 1)
		assert(not ok1 and string.find(err1, "initial position is a continuation byte", 1, true), "got: " .. tostring(err1))

		local ok2, err2 = pcall(utf8.offset, "\x80\x80", 0, 2)
		assert(not ok2 and string.find(err2, "initial position is a continuation byte", 1, true), "got: " .. tostring(err2))

		local ok3, err3 = pcall(utf8.offset, "\x80a", -2)
		assert(not ok3 and string.find(err3, "initial position is a continuation byte", 1, true), "got: " .. tostring(err3))

		-- Valid n=0 lookup inside a multi-byte character returns its full byte span.
		local se1, ee1 = utf8.offset("€", 0, 2)
		assert(se1 == 1 and ee1 == 3)
		local se2, ee2 = utf8.offset("€", 0, 3)
		assert(se2 == 1 and ee2 == 3)

		-- ASCII lead byte must not absorb trailing stray continuation bytes.
		local sa1, ea1 = utf8.offset("a\x80\x80", 1)
		assert(sa1 == 1 and ea1 == 1, "expected 1, 1 got " .. tostring(sa1) .. "," .. tostring(ea1))

		-- Out-of-bounds positive advance returns a single nil.
		assert(select("#", utf8.offset("", 2)) == 1)
		assert(utf8.offset("", 2) == nil)
		assert(select("#", utf8.offset("abc", 2, 4)) == 1)
		assert(utf8.offset("abc", 2, 4) == nil)
		assert(select("#", utf8.offset("abc", 5, 1)) == 1)
		assert(utf8.offset("abc", 5, 1) == nil)
		assert(select("#", utf8.offset("abc", -4)) == 1)
		assert(utf8.offset("abc", -4) == nil)

		-- End-of-string boundary.
		local s3, e3 = utf8.offset("", 1)
		assert(s3 == 1 and e3 == 1)
		local s4, e4 = utf8.offset("abc", 4, 1)
		assert(s4 == 4 and e4 == 4)
		local s5, e5 = utf8.offset("abc", 1, 4)
		assert(s5 == 4 and e5 == 4)

		-- Surrogate (3-byte) and 5-byte / 6-byte Lua UTF-8 sequences.
		local ss, se = utf8.offset("\xed\xa0\x80", 1)
		assert(ss == 1 and se == 3, "surrogate endPos mismatch")
		local s5b, e5b = utf8.offset("\xf8\x88\x80\x80\x80", 1)
		assert(s5b == 1 and e5b == 5, "5-byte endPos mismatch")
		local s6b, e6b = utf8.offset("\xfc\x84\x80\x80\x80\x80", 1)
		assert(s6b == 1 and e6b == 6, "6-byte endPos mismatch")

		-- Explicit nil optional parameter.
		local sn1, en1 = utf8.offset("abc", 2, nil)
		assert(sn1 == 2 and en1 == 2)
		local sn2, en2 = utf8.offset("abc", -1, nil)
		assert(sn2 == 3 and en2 == 3)

		return true
	`
	res, err := evalLua(t, script)
	require.NoError(t, err)
	val, ok := res.First().AsBool()
	require.True(t, ok)
	assert.True(t, val)
}

func TestUTF8CodesStatelessAndLax(t *testing.T) {
	script := `
		-- Verify 3-value stateless iterator return.
		assert(select("#", utf8.codes("a\xc3\xa9")) == 3)
		local iter, state, init = utf8.codes("a\xc3\xa9")
		assert(type(iter) == "function")
		assert(state == "a\xc3\xa9")
		assert(init == 0)

		-- Iterate via generic for.
		local positions, codepoints = {}, {}
		for pos, cp in utf8.codes("a\xc3\xa9b") do
			positions[#positions + 1] = pos
			codepoints[#codepoints + 1] = cp
		end
		assert(#positions == 3)
		assert(positions[1] == 1 and codepoints[1] == 97)
		assert(positions[2] == 2 and codepoints[2] == 0xe9)
		assert(positions[3] == 4 and codepoints[3] == 98)

		-- Stateless reuse with a different string.
		local p, c = iter("xy", 0)
		assert(p == 1 and c == 120)
		p, c = iter("xy", 1)
		assert(p == 2 and c == 121)
		p, c = iter("xy", 2)
		assert(p == nil and c == nil)
		p, c = iter("xy", nil)
		assert(p == 1 and c == 120)
		assert(not pcall(iter, "xy"))

		-- Numeric subject converts to string state.
		local _, numState, numInit = utf8.codes(123)
		assert(type(numState) == "string" and numState == "123" and numInit == 0)

		-- Leading continuation byte errors immediately.
		assert(not pcall(utf8.codes, "\x80"))

		-- Stray continuation byte after valid character yields preceding characters before erroring.
		local yieldedPos, yieldedCp = {}, {}
		local ok = pcall(function()
			for pos, cp in utf8.codes("a\x80") do
				yieldedPos[#yieldedPos + 1] = pos
				yieldedCp[#yieldedCp + 1] = cp
			end
		end)
		assert(not ok)
		assert(#yieldedPos == 1 and yieldedPos[1] == 1 and yieldedCp[1] == 97)

		local mbPos, mbCp = {}, {}
		local okMb = pcall(function()
			for pos, cp in utf8.codes("\xc3\xa9\x80") do
				mbPos[#mbPos + 1] = pos
				mbCp[#mbCp + 1] = cp
			end
		end)
		assert(not okMb)
		assert(#mbPos == 1 and mbPos[1] == 1 and mbCp[1] == 0xe9)

		-- Any truthy value enables lax mode; nil/false keeps strict mode.
		local laxCp
		for _, cp in utf8.codes("\xed\xa0\x80", 1) do
			laxCp = cp
		end
		assert(laxCp == 0xd800)

		local strictOk = pcall(function()
			for _, _ in utf8.codes("\xed\xa0\x80", nil) do end
		end)
		assert(not strictOk)

		-- Overlong sequences are rejected even in lax mode.
		local overlongOk = pcall(function()
			for _, _ in utf8.codes("\xe0\x80\x80", true) do end
		end)
		assert(not overlongOk)

		return true
	`
	res, err := evalLua(t, script)
	require.NoError(t, err)
	val, ok := res.First().AsBool()
	require.True(t, ok)
	assert.True(t, val)

	// Padded string control argument must charge CPU proportional to its length.
	cpuScript := `
		local iter = utf8.codes("a")
		local pos = "0" .. string.rep(" ", 20000)
		for i = 1, 50 do
			iter("a", pos)
		end
		return true
	`
	limits := luascript.Limits{
		MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
		MaxExecutionUnits: 5_000,
		MaxMemoryBytes:    256 * 1024,
	}
	_, err = evalLua(t, cpuScript, limits)
	require.ErrorIs(t, err, luascript.ErrExecutionLimitExceeded)
}

func TestUTF8OptionalNilAndLaxTruthiness(t *testing.T) {
	script := `
		-- utf8.codepoint with nil optionals and truthy lax.
		local a, b = utf8.codepoint("abc", nil, 2)
		assert(a == 97 and b == 98)
		local c = utf8.codepoint("abc", 2, nil)
		assert(c == 98)
		local s = utf8.codepoint("\xed\xa0\x80", nil, nil, "yes")
		assert(s == 0xd800)
		assert(not pcall(utf8.codepoint, "\xed\xa0\x80", nil, nil, false))
		assert(not pcall(utf8.codepoint, "\xf0\x80\x80\x80", 1, -1, true))

		-- utf8.len with nil optionals, truthy lax, overlong rejection, and multi-byte char starting in range.
		assert(utf8.len("abc", nil, nil) == 3)
		assert(utf8.len("abc", nil, 2) == 2)
		assert(utf8.len("abc", 2, nil) == 2)
		assert(utf8.len("\xed\xa0\x80", nil, nil, {}) == 1)
		local n1, p1 = utf8.len("\xed\xa0\x80", nil, nil, nil)
		assert(n1 == nil and p1 == 1)
		local n2, p2 = utf8.len("\xf8\x80\x80\x80\x80", 1, -1, true)
		assert(n2 == nil and p2 == 1)
		local n3, p3 = utf8.len("\xc3\xa9", 1, 1)
		assert(n3 == nil and p3 == 1)
		local n4, p4 = utf8.len("€", 1, 1)
		assert(n4 == nil and p4 == 1)
		local n5, p5 = utf8.len("€", 1, 2)
		assert(n5 == nil and p5 == 1)
		assert(utf8.len("€", 1, 3) == 1)
		local n6, p6 = utf8.len("a€", 1, 3)
		assert(n6 == nil and p6 == 2)

		return true
	`
	res, err := evalLua(t, script)
	require.NoError(t, err)
	val, ok := res.First().AsBool()
	require.True(t, ok)
	assert.True(t, val)
}

func TestUTF8StringToNumberCPUQuota(t *testing.T) {
	padded := strings.Repeat(" ", 64*500) + "1"
	scripts := []string{
		`return function(s) return utf8.char(s) end`,
		`return function(s) return utf8.codepoint("abc", s) end`,
		`return function(s) return utf8.codepoint("abc", 1, s) end`,
		`return function(s) return utf8.len("abc", s) end`,
		`return function(s) return utf8.len("abc", 1, s) end`,
		`return function(s) return utf8.offset("abc", s) end`,
		`return function(s) return utf8.offset("abc", 1, s) end`,
	}
	for _, source := range scripts {
		chunk, err := luascript.Compile("quota.lua", []byte(source), luascript.CompileOptions{})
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
}
