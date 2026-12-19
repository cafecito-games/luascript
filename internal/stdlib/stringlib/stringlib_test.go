package stringlib_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	rt "github.com/cafecito-games/luascript/internal/runtime"
	"github.com/cafecito-games/luascript/internal/stdlib/stringlib"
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

func TestStringFindOffsetsAndNilOptionals(t *testing.T) {
	script := `
		local s1, e1 = string.find("abcdef", "def", 3, true)
		assert(s1 == 4 and e1 == 6, "plain find offset mismatch")

		local s2, e2 = string.find("abcdef", "", 3)
		assert(s2 == 3 and e2 == 2, "empty pattern offset mismatch")

		local s3, e3 = string.find("abcdef", "", 7)
		assert(s3 == 7 and e3 == 6)
		assert(string.find("abcdef", "", 8) == nil)

		local s4, e4 = string.find("abcdef", "def", nil, true)
		assert(s4 == 4 and e4 == 6)

		local s5, e5, c5 = string.find("abcdef", "(d)", nil)
		assert(s5 == 4 and e5 == 4 and c5 == "d")

		assert(string.match("abcdef", "def", nil) == "def")
		return true
	`
	res, err := evalLua(t, script)
	require.NoError(t, err)
	val, ok := res.First().AsBool()
	require.True(t, ok)
	assert.True(t, val)
}

func TestStringGsubFixes(t *testing.T) {
	script := `
		-- Nested replacements must not overwrite the outer match or its captures.
		local swapped, count = string.gsub("ab cd", "(%a)(%a)", function(a, b)
			return b .. string.gsub(a, ".", "%0")
		end)
		assert(swapped == "ba dc" and count == 2)
		local positions, n = string.gsub("ab", "()", function(p) return p end)
		assert(positions == "1a2b3" and n == 3)
		local ids, replaced = string.gsub("unit_2 unit_31", "unit_(%d+)", "mob:%1")
		assert(ids == "mob:2 mob:31" and replaced == 2)

		-- Empty replacement output must not return original string.
		local r1, n1 = string.gsub("aaa", "a", "")
		assert(r1 == "" and n1 == 3)

		local r2, n2 = string.gsub("abc", "a", "")
		assert(r2 == "bc" and n2 == 1)

		-- Numeric subject with 0 matches still returns a string.
		local r3, n3 = string.gsub(123, "x", "y")
		assert(type(r3) == "string" and r3 == "123" and n3 == 0)

		-- Leading '^' anchor matches only at start of string once.
		local r4, n4 = string.gsub("aaa", "^a", "X")
		assert(r4 == "Xaa" and n4 == 1)

		local r5, n5 = string.gsub("baa", "^a", "X")
		assert(r5 == "baa" and n5 == 0)

		local r6, n6 = string.gsub("abc", "^", "X")
		assert(r6 == "Xabc" and n6 == 1)

		-- Negative or zero n performs 0 replacements; nil means unlimited.
		local r7, n7 = string.gsub("aaa", "a", "b", 0)
		assert(r7 == "aaa" and n7 == 0)

		local r8, n8 = string.gsub("aaa", "a", "b", -1)
		assert(r8 == "aaa" and n8 == 0)

		local r9, n9 = string.gsub("aaa", "a", "b", nil)
		assert(r9 == "bbb" and n9 == 3)

		-- Skipped empty match must not increment matchCount.
		local r10, n10 = string.gsub("a", "a*", "X")
		assert(r10 == "X" and n10 == 1)

		local r11, n11 = string.gsub("ab", "a*", "X")
		assert(r11 == "XbX" and n11 == 2)

		-- Replacement '%' scanning edge cases.
		local r12, n12 = string.gsub("a", "a", "%%")
		assert(r12 == "%" and n12 == 1)

		local ok1, err1 = pcall(string.gsub, "a", "a", "%")
		assert(not ok1 and string.find(err1, "invalid use of '%' in replacement string", 1, true))

		local ok2, err2 = pcall(string.gsub, "a", "a", "abc%")
		assert(not ok2 and string.find(err2, "invalid use of '%' in replacement string", 1, true))

		local ok3, err3 = pcall(string.gsub, "a", "a", "%\n")
		assert(not ok3 and string.find(err3, "invalid use of '%' in replacement string", 1, true))

		local ok4, err4 = pcall(string.gsub, "a", "a", "%z")
		assert(not ok4 and string.find(err4, "invalid use of '%' in replacement string", 1, true))

		-- Pattern with more than 9 captures in gsub must not panic.
		local p15 = string.rep("(a)", 15)
		local r13, n13 = string.gsub(string.rep("a", 15), p15, "%1-%9")
		assert(r13 == "a-a" and n13 == 1)

		return true
	`
	res, err := evalLua(t, script)
	require.NoError(t, err)
	val, ok := res.First().AsBool()
	require.True(t, ok)
	assert.True(t, val)

	// Direct single-buffer replacement expansion fits under 64KB for a 25KB subject.
	gsubMemLimits := luascript.Limits{
		MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
		MaxExecutionUnits: 500_000,
		MaxMemoryBytes:    64 * 1024,
	}
	res, err = evalLua(t, `local r, n = string.gsub(string.rep("a", 25000), "^.*", "%0", 1); return #r, n`, gsubMemLimits)
	require.NoError(t, err)
	gsubLen, ok := res.First().AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(25000), gsubLen)
}

func TestStringGmatchCaretAndMemoryQuota(t *testing.T) {
	script := `
		-- Per Lua 5.5, leading '^' in gmatch is a literal character, not an anchor.
		local out = {}
		for m in string.gmatch("^a^b", "^%a") do
			out[#out + 1] = m
		end
		assert(#out == 2 and out[1] == "^a" and out[2] == "^b")

		local none = {}
		for m in string.gmatch("ab", "^a") do
			none[#none + 1] = m
		end
		assert(#none == 0)

		-- Explicit nil init parameter.
		local words = {}
		for w in string.gmatch("one two", "%a+", nil) do
			words[#words + 1] = w
		end
		assert(#words == 2 and words[1] == "one" and words[2] == "two")

		local small = string.gmatch("a1 b2", "()(%a)(%d)")
		local large = string.gmatch("c34 d56", "()(%a)(%d)(%d)")
		local p, a, b = small()
		local q, x, y, z = large()
		assert(p == 1 and a == "a" and b == "1")
		assert(q == 1 and x == "c" and y == "3" and z == "4")
		assert(table.concat({small()}) == "4b2")
		assert(table.concat({large()}) == "5d56")
		assert(select("#", small()) == 0 and select("#", large()) == 0)

		-- Exhausted gmatch iterator returns 0 values (not 1 nil).
		local iter = ("ab"):gmatch("a")
		assert(select("#", iter()) == 1)
		assert(select("#", iter()) == 0)
		assert(select("#", iter()) == 0)
		assert(select("#", ("ab"):gmatch("^a")()) == 0)

		return true
	`
	res, err := evalLua(t, script)
	require.NoError(t, err)
	val, ok := res.First().AsBool()
	require.True(t, ok)
	assert.True(t, val)

	// Retaining many distinct compiled patterns via gmatch closures must hit memory quota.
	quotaScript := `
		local base = string.rep("a", 200)
		local iters = {}
		for i = 1, 50 do
			iters[i] = string.gmatch("x", base .. tostring(i))
		end
		return #iters
	`
	limits := luascript.Limits{
		MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
		MaxExecutionUnits: 500_000,
		MaxMemoryBytes:    64 * 1024,
	}
	_, err = evalLua(t, quotaScript, limits)
	require.ErrorIs(t, err, luascript.ErrMemoryLimitExceeded)

	// Draining many gmatch iterators in a loop must not leak compiled-pattern memory.
	// 400 iterations (which previously exhausted the 128 KiB default quota) now fit
	// easily under 64 KiB, and 2000 iterations use far less than one compiled pattern
	// (~430 bytes) per iteration.
	drainLimits := luascript.Limits{
		MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
		MaxExecutionUnits: 50_000_000,
		MaxMemoryBytes:    64 * 1024,
	}
	res400, err := evalLua(t, `
		local words = 0
		for _ = 1, 400 do
			for _ in ("alpha beta gamma"):gmatch("%a+") do
				words = words + 1
			end
		end
		return words
	`, drainLimits)
	require.NoError(t, err)
	words400, ok := res400.First().AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(1200), words400)

	drainLimits2000 := luascript.Limits{
		MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
		MaxExecutionUnits: 50_000_000,
		MaxMemoryBytes:    256 * 1024,
	}
	res2000, err := evalLua(t, `
		local words = 0
		for _ = 1, 2000 do
			for _ in ("alpha beta gamma"):gmatch("%a+") do
				words = words + 1
			end
		end
		return words
	`, drainLimits2000)
	require.NoError(t, err)
	words2000, ok := res2000.First().AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(6000), words2000)
	// Per-iteration overhead is only the iterator GoFunction + captured substrings (~70 B/iter),
	// not a ~430 B compiled pattern per call.
	assert.Less(t, res2000.Usage.MemoryBytes, uint64(2000*100))
}

func TestPatternTrackbackOverflowIsCatchableError(t *testing.T) {
	script := `
		local s = string.rep("a", 1100)
		local p = string.rep("a-", 1100) .. "b"
		local ok, err = pcall(string.match, s, p)
		assert(not ok, "expected pattern too complex error")
		assert(string.find(err, "pattern too complex", 1, true), "unexpected error: " .. tostring(err))
		return true
	`
	res, err := evalLua(t, script)
	require.NoError(t, err)
	val, ok := res.First().AsBool()
	require.True(t, ok)
	assert.True(t, val)
}

func TestStringFormatStrictParsingAndEdgeCases(t *testing.T) {
	script := `
		-- Valid formatting edge cases.
		assert(string.format("%d/%i/%u", math.mininteger, math.maxinteger, -1) ==
			"-9223372036854775808/9223372036854775807/18446744073709551615")
		assert(string.format("[%u][%d][%i]%%", -1, math.mininteger, 9) ==
			"[18446744073709551615][-9223372036854775808][9]%")
		assert(string.format("%i:%d:%u", "42", -3.0, 0) == "42:-3:0")
		assert(string.format("%d:%+d:%04i:%.0u", 7, 7, -7, 0) == "7:+7:-007:")
		assert(not pcall(string.format, "%d", 1.5))
		assert(string.format("%o", -1) == "1777777777777777777777")
		assert(string.format("%#x", 0) == "0")
		assert(string.format("%#X", 0) == "0")
		assert(string.format("%#x", 255) == "0xff")
		assert(string.format("%#X", 255) == "0XFF")
		assert(string.format("%#5x", 0) == "    0")
		assert(string.format("%#.0x", 0) == "")
		assert(string.format("%#o", 0) == "0")
		assert(string.format("%#.0o", 0) == "0")
		assert(string.format("%#o", 8) == "010")
		assert(string.format("%c", 65) == "A")
		assert(string.format("%4c", 65) == "   A")
		assert(string.format("%-4c", 65) == "A   ")
		assert(string.format("%------4d", 7) == "7   ")
		assert(string.format("%%") == "%")

		-- Malformed format strings and Go-only verbs must error.
		local bad = {
			{"%1.2.3f", 1.5},
			{"%1-5d", 1},
			{"%10%d", 1},
			{"%10%", 1},
			{"%b", 1},
			{"%U", 65},
			{"%t", true},
			{"%.0c", 65},
			{"%+x", 1},
			{"% x", 1},
			{"%+o", 1},
			{"%+u", 1},
			{"%#d", 1},
			{"%0s", "a"},
			{"%10q", "a"},
		}
		for _, tc in ipairs(bad) do
			local ok = pcall(string.format, tc[1], tc[2])
			assert(not ok, "expected error for format " .. tc[1])
		end

		-- Swapped length/precision error messages fixed.
		local okLen, errLen = pcall(string.format, "%100d", 1)
		assert(not okLen and string.find(errLen, "length too long", 1, true), "got: " .. tostring(errLen))
		local okPrec, errPrec = pcall(string.format, "%.100d", 1)
		assert(not okPrec and string.find(errPrec, "precision too long", 1, true), "got: " .. tostring(errPrec))

		return true
	`
	res, err := evalLua(t, script)
	require.NoError(t, err)
	val, ok := res.First().AsBool()
	require.True(t, ok)
	assert.True(t, val)
}

func TestStringFormatQRoundTrip(t *testing.T) {
	vm, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	formatCase := func(expr string) string {
		t.Helper()
		chunk, compileErr := luascript.Compile("fmt.lua", []byte("return string.format('%q', "+expr+")"), luascript.CompileOptions{})
		require.NoError(t, compileErr)
		res, evalErr := vm.Eval(chunk, luascript.CallOptions{})
		require.NoError(t, evalErr)
		s, ok := res.First().AsString()
		require.True(t, ok)
		return s
	}

	// String with quotes, backslashes, newlines, control chars before digits, high bytes.
	quotedStr := formatCase(`"a\"b\\c\nd\x000\x012\x7f\x80\xff"`)
	assert.NotContains(t, quotedStr, `\u`)
	assert.NotContains(t, quotedStr, `\U`)
	roundTripChunk, err := luascript.Compile("rt.lua", []byte(`return `+quotedStr+` == "a\"b\\c\nd\x000\x012\x7f\x80\xff"`), luascript.CompileOptions{})
	require.NoError(t, err)
	rtRes, err := vm.Eval(roundTripChunk, luascript.CallOptions{})
	require.NoError(t, err)
	okBool, ok := rtRes.First().AsBool()
	require.True(t, ok)
	assert.True(t, okBool)

	// math.mininteger must round-trip as an integer, not a float.
	quotedMinInt := formatCase(`math.mininteger`)
	assert.Equal(t, "0x8000000000000000", quotedMinInt)
	minIntChunk, err := luascript.Compile("minint.lua", []byte(`local v = `+quotedMinInt+`; return math.type(v) == "integer" and v == math.mininteger`), luascript.CompileOptions{})
	require.NoError(t, err)
	minIntRes, err := vm.Eval(minIntChunk, luascript.CallOptions{})
	require.NoError(t, err)
	okBool, ok = minIntRes.First().AsBool()
	require.True(t, ok)
	assert.True(t, okBool)

	// Floats round-trip bit-exactly including -0.0, 1/3, inf, -inf, nan.
	quotedNegZero := formatCase(`-0.0`)
	negZeroChunk, err := luascript.Compile("negzero.lua", []byte(`local v = `+quotedNegZero+`; return v == 0 and (1 / v) == -math.huge`), luascript.CompileOptions{})
	require.NoError(t, err)
	negZeroRes, err := vm.Eval(negZeroChunk, luascript.CallOptions{})
	require.NoError(t, err)
	okBool, ok = negZeroRes.First().AsBool()
	require.True(t, ok)
	assert.True(t, okBool)

	quotedThird := formatCase(`1 / 3`)
	thirdChunk, err := luascript.Compile("third.lua", []byte(`return `+quotedThird+` == (1 / 3)`), luascript.CompileOptions{})
	require.NoError(t, err)
	thirdRes, err := vm.Eval(thirdChunk, luascript.CallOptions{})
	require.NoError(t, err)
	okBool, ok = thirdRes.First().AsBool()
	require.True(t, ok)
	assert.True(t, okBool)

	assert.Equal(t, "1e9999", formatCase(`math.huge`))
	assert.Equal(t, "-1e9999", formatCase(`-math.huge`))
	assert.Equal(t, "(0/0)", formatCase(`0 / 0`))
}

func TestStringFormatMemoryQuotaPreReservation(t *testing.T) {
	limits := luascript.Limits{
		MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
		MaxExecutionUnits: 500_000,
		MaxMemoryBytes:    32 * 1024,
	}

	// Printable string that fits within 32KB must not be rejected by over-reservation.
	qPrintable := `
		return #string.format("%q", string.rep("a", 10000))
	`
	res, err := evalLua(t, qPrintable, limits)
	require.NoError(t, err)
	printableLen, ok := res.First().AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(10002), printableLen)

	// Control-byte string expands up to 4x under %q; must hit memory limit before quoting.
	qScript := `
		local s = string.rep("\x010", 5000)
		return string.format("%q", s)
	`
	_, err = evalLua(t, qScript, limits)
	require.ErrorIs(t, err, luascript.ErrMemoryLimitExceeded)

	// Huge floats formatted with %f expand to ~316 bytes each.
	fScript := `
		local args = {}
		for i = 1, 150 do
			args[i] = 1e308
		end
		return string.format(string.rep("%f", 150), table.unpack(args))
	`
	_, err = evalLua(t, fScript, limits)
	require.ErrorIs(t, err, luascript.ErrMemoryLimitExceeded)
}

func TestStringLowerUpperRepByteSubAndArithCPU(t *testing.T) {
	script := `
		-- Strictly ASCII lower/upper: non-ASCII UTF-8 bytes are untouched.
		local s = "AbC\xc4\xb0\xc3\x9f\xc3\xa9"
		local lo = string.lower(s)
		assert(lo == "abc\xc4\xb0\xc3\x9f\xc3\xa9" and #lo == #s)
		local hi = string.upper(s)
		assert(hi == "ABC\xc4\xb0\xc3\x9f\xc3\xa9" and #hi == #s)

		-- string.rep with negative n returns "", nil separator works.
		assert(string.rep("abc", -5) == "")
		assert(string.rep("abc", 0) == "")
		assert(string.rep("abc", 3, nil) == "abcabcabc")
		assert(string.rep("a", 3, ",") == "a,a,a")
		assert(string.rep("", 3, ",") == ",,")

		-- Explicit nil optional parameters for string.byte and string.sub.
		local b1, b2 = string.byte("abc", nil, 2)
		assert(b1 == 97 and b2 == 98)
		assert(string.byte("abc", 2, nil) == 98)
		assert(string.sub("abcdef", 3, nil) == "cdef")

		return true
	`
	res, err := evalLua(t, script)
	require.NoError(t, err)
	val, ok := res.First().AsBool()
	require.True(t, ok)
	assert.True(t, val)

	// String arithmetic charges CPU proportional to string length.
	arithScript := `
		local pad = string.rep(" ", 20000) .. "1"
		local sum = 0
		for i = 1, 50 do
			sum = sum + (pad + 1)
		end
		return sum
	`
	limits := luascript.Limits{
		MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
		MaxExecutionUnits: 5_000,
		MaxMemoryBytes:    256 * 1024,
	}
	_, err = evalLua(t, arithScript, limits)
	require.ErrorIs(t, err, luascript.ErrExecutionLimitExceeded)

	// ASCII case conversion uses a single result buffer matching its memory charge.
	caseLimits := luascript.Limits{
		MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
		MaxExecutionUnits: 500_000,
		MaxMemoryBytes:    64 * 1024,
	}
	res, err = evalLua(t, `return #string.lower(string.rep("A", 25000))`, caseLimits)
	require.NoError(t, err)
	lowerLen, ok := res.First().AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(25000), lowerLen)
}

func TestPatternSoftCPULimitAccounting(t *testing.T) {
	r := rt.New(nil)
	pkg := stringlib.Load(r)
	matchFn := pkg.Get(rt.StringValue("match"))
	require.False(t, matchFn.IsNil())

	// Push a context with ONLY a soft CPU limit (hard CPU limit == 0 => UnusedCPU() == 0).
	r.PushContext(rt.RuntimeContextDef{
		SoftLimits: rt.RuntimeResources{Cpu: 100},
	})
	defer r.PopContext()

	term := rt.NewTerminationWith(nil, 1, false)
	subject := rt.StringValue("aaaaaaaaaaaa")
	pat := rt.StringValue("a?a?a?a?a?a?a?a?b")
	err := rt.Call(r.MainThread(), matchFn, []rt.Value{subject, pat}, term)
	require.NoError(t, err)
	assert.True(t, term.Get(0).IsNil())
	assert.Greater(t, r.UsedResources().Cpu, uint64(100))
	assert.True(t, r.Due())
}

func TestStringArithMetamethodNoUseAfterFree(t *testing.T) {
	script := `
		local ops = {
			{ "__add", 42 },
			{ "__sub", 11 },
			{ "__mul", 22 },
			{ "__div", 33 },
			{ "__idiv", 44 },
			{ "__mod", 55 },
			{ "__pow", 66 },
		}
		local sm = getmetatable("")
		for _, pair in ipairs(ops) do
			local name, expected = pair[1], pair[2]
			local obj = setmetatable({}, {
				[name] = function(a, b)
					assert(a == "a")
					return expected, "ignored-extra"
				end,
			})
			for i = 1, 20 do
				local got = sm[name]("a", obj)
				assert(got == expected, name .. " returned " .. tostring(got))
			end

			-- Metamethod returning 0 values yields nil cleanly.
			local emptyObj = setmetatable({}, {
				[name] = function() end,
			})
			assert(sm[name]("a", emptyObj) == nil)

			-- Metamethod raising an error propagates cleanly without pool corruption.
			local errObj = setmetatable({}, {
				[name] = function() error("meta-boom", 0) end,
			})
			local ok, err = pcall(sm[name], "a", errObj)
			assert(not ok and err == "meta-boom")
		end

		-- Operator syntax also delegates cleanly.
		local tAdd = setmetatable({}, { __add = function() return 42 end })
		assert(("a" + tAdd) == 42)
		local tMod = setmetatable({}, { __mod = function() return 99 end })
		assert(("a" % tMod) == 99)
		return true
	`
	res, err := evalLua(t, script)
	require.NoError(t, err)
	val, ok := res.First().AsBool()
	require.True(t, ok)
	assert.True(t, val)
}

func TestStringLibStringToNumberCPUQuota(t *testing.T) {
	padded := strings.Repeat(" ", 64*500) + "1"
	scripts := []string{
		`return function(s) return string.format("%c", s) end`,
		`return function(s) return string.format("%d", s) end`,
		`return function(s) return string.format("%f", s) end`,
		`return function(s) return string.byte("abc", s) end`,
		`return function(s) return string.byte("abc", 1, s) end`,
		`return function(s) return string.char(s) end`,
		`return function(s) return string.rep("a", s) end`,
		`return function(s) return string.sub("abc", s) end`,
		`return function(s) return string.sub("abc", 1, s) end`,
		`return function(s) return string.find("abc", "a", s) end`,
		`return function(s) return string.match("abc", "a", s) end`,
		`return function(s) return string.gmatch("abc", "a", s) end`,
		`return function(s) return string.gsub("abc", "a", "b", s) end`,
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

func TestPatternCompilationIncrementalMemoryQuota(t *testing.T) {
	limits := luascript.Limits{
		MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
		MaxExecutionUnits: 500_000,
		MaxMemoryBytes:    16 * 1024,
	}
	_, err := evalLua(t, `return string.match("x", string.rep("a", 5000))`, limits)
	require.ErrorIs(t, err, luascript.ErrMemoryLimitExceeded)
}

func TestStringFormatInfNaNNulFastPathAndPerfHelpers(t *testing.T) {
	script := `
		-- Inf and NaN formatting per Lua 5.5.
		assert(string.format("%f", math.huge) == "inf")
		assert(string.format("%F", math.huge) == "INF")
		assert(string.format("%e", math.huge) == "inf")
		assert(string.format("%E", math.huge) == "INF")
		assert(string.format("%g", math.huge) == "inf")
		assert(string.format("%G", math.huge) == "INF")
		assert(string.format("%a", math.huge) == "inf")
		assert(string.format("%A", math.huge) == "INF")
		-- Minimal binary exponent for %a, %A, and %q floats (Lua 5.5 / C99).
		assert(string.format("%a", 1.0) == "0x1p+0")
		assert(string.format("%a", 0.0) == "0x0p+0")
		assert(string.format("%a", 255.5) == "0x1.ffp+7")
		assert(string.format("%a", 1e300) == "0x1.7e43c8800759cp+996")
		assert(string.format("%A", 1.5) == "0X1.8P+0")
		assert(string.format("%10a", 1.0) == "    0x1p+0")
		assert(string.format("%-10a", 1.0) == "0x1p+0    ")
		assert(string.format("%q", 1.0) == "0x1p+0")
		assert(string.format("%q", 0.1) == "0x1.999999999999ap-4")
		assert(string.format("%e", 1.0) == "1.000000e+00")
		assert(string.format("%f", -math.huge) == "-inf")
		assert(string.format("%F", -math.huge) == "-INF")
		assert(string.format("%+f", math.huge) == "+inf")
		assert(string.format("% f", math.huge) == " inf")
		assert(string.format("%+f", -math.huge) == "-inf")
		assert(string.format("% f", -math.huge) == "-inf")
		assert(string.format("%6f", math.huge) == "   inf")
		assert(string.format("%-6f", math.huge) == "inf   ")
		assert(string.format("%06f", math.huge) == "   inf")
		assert(string.format("%+06F", math.huge) == "  +INF")
		assert(string.format("%.2f", math.huge) == "inf")

		local nan = 0 / 0
		assert(string.format("%f", nan) == "nan")
		assert(string.format("%F", nan) == "NAN")
		assert(string.format("%E", nan) == "NAN")
		assert(string.format("%G", nan) == "NAN")
		assert(string.format("%A", nan) == "NAN")
		assert(string.format("%+f", nan) == "+nan")
		assert(string.format("% f", nan) == " nan")
		assert(string.format("%06f", nan) == "   nan")

		-- Embedded NUL bytes allowed in plain %s, rejected with any modifier.
		assert(string.format("%s", "a\0b") == "a\0b")
		local ok1, err1 = pcall(string.format, "%5s", "a\0b")
		assert(not ok1 and string.find(err1, "string contains zeros", 1, true), "got: " .. tostring(err1))
		local ok2, err2 = pcall(string.format, "%.1s", "a\0b")
		assert(not ok2 and string.find(err2, "string contains zeros", 1, true), "got: " .. tostring(err2))
		local ok3, err3 = pcall(string.format, "%-s", "a\0b")
		assert(not ok3 and string.find(err3, "string contains zeros", 1, true), "got: " .. tostring(err3))
		local nulObj = setmetatable({}, { __tostring = function() return "x\0y" end })
		local ok4, err4 = pcall(string.format, "%4s", nulObj)
		assert(not ok4 and string.find(err4, "string contains zeros", 1, true), "got: " .. tostring(err4))

		-- Leading ']' range in bracket class.
		assert(string.match("_", "[]-a]") == "_")
		assert(string.match("b", "[^]-a]") == "b")
		assert(string.match("_", "[^]-a]") == nil)

		-- string.gsub callback reusing Termination across matches (varying return counts).
		local callIndex = 0
		local replaced, count = string.gsub("a1b2c3d4", "%a", function(ch)
			callIndex = callIndex + 1
			if callIndex == 1 then
				return ch:upper()
			elseif callIndex == 2 then
				return -- 0 values -> keep original
			elseif callIndex == 3 then
				return false -- keep original
			else
				return "Z", "ignored"
			end
		end)
		assert(replaced == "A1b2c3Z4" and count == 4, "got: " .. tostring(replaced))

		-- string.reverse edge cases.
		assert(string.reverse("") == "")
		assert(string.reverse("x") == "x")
		assert(string.reverse("abcdef") == "fedcba")
		assert(string.reverse(1234) == "4321")

		-- string.rep doubling-copy growth with separator across sizes.
		for _, n in ipairs({1, 2, 3, 4, 5, 6, 7, 8, 15, 16, 17, 63, 64, 65}) do
			local got = string.rep("ab", n, ",")
			local expectedParts = {}
			for i = 1, n do expectedParts[i] = "ab" end
			assert(got == table.concat(expectedParts, ","), "rep mismatch for n=" .. n)

			local emptyGot = string.rep("", n, "::")
			assert(emptyGot == string.rep("::", n - 1), "empty rep mismatch for n=" .. n)
		end

		return true
	`
	res, err := evalLua(t, script)
	require.NoError(t, err)
	val, ok := res.First().AsBool()
	require.True(t, ok)
	assert.True(t, val)

	// Plain string %s fast path avoids double memory charging.
	tightLimits := luascript.Limits{
		MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
		MaxExecutionUnits: 500_000,
		MaxMemoryBytes:    48 * 1024,
	}
	res, err = evalLua(t, `local s = string.rep("a", 18000); return #string.format("%s", s)`, tightLimits)
	require.NoError(t, err)
	formattedLen, ok := res.First().AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(18000), formattedLen)
}

func TestPatternCacheAnchorIsolationAndVMReset(t *testing.T) {
	// Patterns differing only in start-anchor interpretation (^a in match vs gmatch)
	// and patterns with vs without leading ^ must never collide in the cache.
	script := `
		assert(string.match("ab", "^a") == "a")
		assert(string.match("^ab", "^a") == nil)
		local g1 = {}
		for m in string.gmatch("^ab", "^a") do g1[#g1 + 1] = m end
		assert(#g1 == 1 and g1[1] == "^a")
		assert(string.match("ab", "^a") == "a")
		assert(string.match("ba", "a") == "a")
		assert(string.match("ba", "^a") == nil)
		return true
	`
	res, err := evalLua(t, script)
	require.NoError(t, err)
	val, ok := res.First().AsBool()
	require.True(t, ok)
	assert.True(t, val)

	// Cache entries must not survive a VM reset: running the same script before and
	// after vm.Reset must report identical memory and CPU usage.
	limits := luascript.Limits{
		MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
		MaxExecutionUnits: 500_000,
		MaxMemoryBytes:    128 * 1024,
	}
	vm, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
	require.NoError(t, err)

	chunk, err := luascript.Compile(
		"pattern_reset_test.lua",
		[]byte(`return string.match("key = value_123", "^(%w+)%s*=%s*([%w_.]+)$")`),
		luascript.CompileOptions{},
	)
	require.NoError(t, err)

	firstRes, err := vm.Eval(chunk, luascript.CallOptions{})
	require.NoError(t, err)
	require.NoError(t, vm.Reset(limits))
	secondRes, err := vm.Eval(chunk, luascript.CallOptions{})
	require.NoError(t, err)

	assert.Equal(t, firstRes.Usage.MemoryBytes, secondRes.Usage.MemoryBytes)
	assert.Equal(t, firstRes.Usage.ExecutionUnits, secondRes.Usage.ExecutionUnits)
}

func TestPatternCacheReducesAllocationsForConstantPattern(t *testing.T) {
	limits := luascript.Limits{
		MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
		MaxExecutionUnits: 5_000_000,
		MaxMemoryBytes:    512 * 1024,
	}
	vm, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
	require.NoError(t, err)

	constChunk, err := luascript.Compile("const_pattern.lua", []byte(`
		local count = 0
		for i = 1, 200 do
			if string.match("key = value_123", "^(%w+)%s*=%s*([%w_.]+)$") then
				count = count + 1
			end
		end
		return count
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	distinctChunk, err := luascript.Compile("distinct_pattern.lua", []byte(`
		local patterns = {}
		for i = 1, 200 do
			patterns[i] = "^(%w+)%s*=%s*([%w_.]+)" .. string.char(65 + (i % 26)) .. "$"
		end
		local count = 0
		for i = 1, 200 do
			if string.match("key = value_123A", patterns[i]) then
				count = count + 1
			end
		end
		return count
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	constAllocs := testing.AllocsPerRun(5, func() {
		_, evalErr := vm.Eval(constChunk, luascript.CallOptions{})
		require.NoError(t, evalErr)
	})
	distinctAllocs := testing.AllocsPerRun(5, func() {
		_, evalErr := vm.Eval(distinctChunk, luascript.CallOptions{})
		require.NoError(t, evalErr)
	})
	assert.Less(t, constAllocs, distinctAllocs)
}

func BenchmarkStringMatchConstantPattern(b *testing.B) {
	limits := luascript.Limits{
		MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
		MaxExecutionUnits: 5_000_000,
		MaxMemoryBytes:    512 * 1024,
	}
	vm, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
	if err != nil {
		b.Fatal(err)
	}
	chunk, err := luascript.Compile("bench_const_pattern.lua", []byte(`
		local count = 0
		for i = 1, 100 do
			if string.match("key = value_123", "^(%w+)%s*=%s*([%w_.]+)$") then
				count = count + 1
			end
		end
		return count
	`), luascript.CompileOptions{})
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, err := vm.Eval(chunk, luascript.CallOptions{}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkStringMatchDistinctPatterns(b *testing.B) {
	limits := luascript.Limits{
		MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
		MaxExecutionUnits: 5_000_000,
		MaxMemoryBytes:    512 * 1024,
	}
	vm, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
	if err != nil {
		b.Fatal(err)
	}
	chunk, err := luascript.Compile("bench_distinct_pattern.lua", []byte(`
		local patterns = {}
		for i = 1, 100 do
			patterns[i] = "^(%w+)%s*=%s*([%w_.]+)" .. tostring(i) .. "$"
		end
		local count = 0
		for i = 1, 100 do
			if string.match("key = value_1231", patterns[i]) then
				count = count + 1
			end
		end
		return count
	`), luascript.CompileOptions{})
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, err := vm.Eval(chunk, luascript.CallOptions{}); err != nil {
			b.Fatal(err)
		}
	}
}

func TestFormatLeadingLiteralAndDecimal(t *testing.T) {
	for _, tc := range []struct{ format, want string }{
		{"a%d", "a-1"}, {"prefix_%i:%d", "prefix_-1:7"}, {"item_%u%%", "item_18446744073709551615%"},
		{"%%:%d", "%:-1"}, {"%d%d", "-17"}, {"x%04d", "x-001"}, {"abc%dxyz", "abc-1xyz"},
	} {
		result, err := evalLua(t, "return string.format('"+tc.format+"',-1,7)")
		require.NoError(t, err)
		assert.Equal(t, luascript.String(tc.want), result.First())
	}
}
