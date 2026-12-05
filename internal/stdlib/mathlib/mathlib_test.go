package mathlib_test

import (
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

func evalLua(t *testing.T, source string) luascript.EvalResult {
	t.Helper()
	chunk, err := luascript.Compile("mathlib_test.lua", []byte(source), luascript.CompileOptions{})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	result, err := vm.Eval(chunk, luascript.CallOptions{})
	require.NoError(t, err)
	return result
}

func evalLuaError(t *testing.T, source string) error {
	t.Helper()
	chunk, err := luascript.Compile("mathlib_test.lua", []byte(source), luascript.CompileOptions{})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	_, err = vm.Eval(chunk, luascript.CallOptions{})
	require.Error(t, err)
	return err
}

func TestFloorAndCeilBoundaries(t *testing.T) {
	result := evalLua(t, `
		local two63 = 2.0 ^ 63
		local negTwo63 = -two63
		local belowTwo63 = two63 - 1024.0

		assert(math.type(math.floor(two63)) == "float")
		assert(math.floor(two63) == two63)
		assert(math.type(math.ceil(two63)) == "float")
		assert(math.ceil(two63) == two63)

		assert(math.type(math.floor(negTwo63)) == "integer")
		assert(math.floor(negTwo63) == math.mininteger)
		assert(math.type(math.ceil(negTwo63)) == "integer")
		assert(math.ceil(negTwo63) == math.mininteger)

		assert(math.type(math.floor(belowTwo63)) == "integer")
		assert(math.floor(belowTwo63) == 9223372036854774784)
		assert(math.type(math.ceil(belowTwo63)) == "integer")
		assert(math.ceil(belowTwo63) == 9223372036854774784)

		assert(math.type(math.floor(math.maxinteger)) == "integer")
		assert(math.floor(math.maxinteger) == math.maxinteger)
		assert(math.type(math.ceil(math.mininteger)) == "integer")
		assert(math.ceil(math.mininteger) == math.mininteger)

		assert(math.type(math.floor(math.huge)) == "float")
		assert(math.floor(math.huge) == math.huge)
		assert(math.type(math.ceil(-math.huge)) == "float")
		assert(math.ceil(-math.huge) == -math.huge)

		local nanFloor = math.floor(0/0)
		local nanCeil = math.ceil(0/0)
		assert(nanFloor ~= nanFloor)
		assert(nanCeil ~= nanCeil)

		assert(math.floor("3.7") == 3 and math.type(math.floor("3.7")) == "integer")
		assert(math.ceil("-3.7") == -3 and math.type(math.ceil("-3.7")) == "integer")
		assert(math.floor("9223372036854775807") == two63 and math.type(math.floor("9223372036854775807")) == "float")
		assert(math.ceil("9223372036854775807") == two63 and math.type(math.ceil("9223372036854775807")) == "float")
		return true
	`)
	ok, valid := result.First().AsBool()
	require.True(t, valid)
	assert.True(t, ok)
}

func TestFmod(t *testing.T) {
	result := evalLua(t, `
		assert(math.fmod(-5, 3) == -2 and math.type(math.fmod(-5, 3)) == "integer")
		assert(math.fmod(5, -3) == 2 and math.type(math.fmod(5, -3)) == "integer")
		assert(math.fmod(-5, -3) == -2 and math.type(math.fmod(-5, -3)) == "integer")
		assert(math.fmod(5, 3) == 2 and math.type(math.fmod(5, 3)) == "integer")
		assert(math.fmod(math.mininteger, -1) == 0 and math.type(math.fmod(math.mininteger, -1)) == "integer")

		assert(math.fmod(-5.5, 3) == -2.5 and math.type(math.fmod(-5.5, 3)) == "float")
		assert(math.fmod(5.5, -3) == 2.5 and math.type(math.fmod(5.5, -3)) == "float")
		assert(math.fmod("-5", "3") == -2.0 and math.type(math.fmod("-5", "3")) == "float")
		assert(math.fmod("-5.5", "3") == -2.5 and math.type(math.fmod("-5.5", "3")) == "float")

		local nan1 = math.fmod(5.0, 0)
		local nan2 = math.fmod(5, 0.0)
		local nan3 = math.fmod(5.0, 0.0)
		local nan4 = math.fmod(math.huge, 1)
		assert(nan1 ~= nan1 and math.type(nan1) == "float")
		assert(nan2 ~= nan2 and math.type(nan2) == "float")
		assert(nan3 ~= nan3 and math.type(nan3) == "float")
		assert(nan4 ~= nan4 and math.type(nan4) == "float")
		assert(math.fmod(1, math.huge) == 1.0)
		return true
	`)
	ok, valid := result.First().AsBool()
	require.True(t, valid)
	assert.True(t, ok)

	err := evalLuaError(t, `return math.fmod(5, 0)`)
	assert.Contains(t, err.Error(), "zero")
	err = evalLuaError(t, `return math.fmod("not-a-number", 3)`)
	assert.Contains(t, err.Error(), "#1 must be a number")
	err = evalLuaError(t, `return math.fmod(3, "not-a-number")`)
	assert.Contains(t, err.Error(), "#2 must be a number")
}

func TestModf(t *testing.T) {
	result := evalLua(t, `
		local integerPart, fractionalPart

		integerPart, fractionalPart = math.modf(3.5)
		assert(integerPart == 3 and math.type(integerPart) == "integer")
		assert(fractionalPart == 0.5 and math.type(fractionalPart) == "float")

		integerPart, fractionalPart = math.modf(-3.5)
		assert(integerPart == -3 and math.type(integerPart) == "integer")
		assert(fractionalPart == -0.5 and math.type(fractionalPart) == "float")

		integerPart, fractionalPart = math.modf(-0.5)
		assert(integerPart == 0 and math.type(integerPart) == "integer")
		assert(fractionalPart == -0.5 and math.type(fractionalPart) == "float")

		integerPart, fractionalPart = math.modf("3.5")
		assert(integerPart == 3 and math.type(integerPart) == "integer")
		assert(fractionalPart == 0.5 and math.type(fractionalPart) == "float")

		integerPart, fractionalPart = math.modf("42")
		assert(integerPart == 42 and math.type(integerPart) == "integer")
		assert(fractionalPart == 0.0 and math.type(fractionalPart) == "float")

		integerPart, fractionalPart = math.modf(math.maxinteger)
		assert(integerPart == math.maxinteger and math.type(integerPart) == "integer")
		assert(fractionalPart == 0.0 and math.type(fractionalPart) == "float")

		local two63 = 2.0 ^ 63
		integerPart, fractionalPart = math.modf(two63)
		assert(integerPart == two63 and math.type(integerPart) == "float")
		assert(fractionalPart == 0.0 and math.type(fractionalPart) == "float")

		integerPart, fractionalPart = math.modf("9223372036854775807")
		assert(integerPart == two63 and math.type(integerPart) == "float")
		assert(fractionalPart == 0.0 and math.type(fractionalPart) == "float")

		integerPart, fractionalPart = math.modf(-two63)
		assert(integerPart == math.mininteger and math.type(integerPart) == "integer")
		assert(fractionalPart == 0.0 and math.type(fractionalPart) == "float")

		integerPart, fractionalPart = math.modf(math.huge)
		assert(integerPart == math.huge and fractionalPart == 0.0)
		integerPart, fractionalPart = math.modf(-math.huge)
		assert(integerPart == -math.huge and fractionalPart == 0.0)

		integerPart, fractionalPart = math.modf(0/0)
		assert(integerPart ~= integerPart and fractionalPart ~= fractionalPart)
		return true
	`)
	ok, valid := result.First().AsBool()
	require.True(t, valid)
	assert.True(t, ok)

	err := evalLuaError(t, `return math.modf("bad")`)
	assert.Contains(t, err.Error(), "#1 must be a number")
}

func TestLogPrecisionAndOptionalNil(t *testing.T) {
	result := evalLua(t, `
		assert(math.log(1000, 10) == 3.0)
		assert(math.log(1000000, 10) == 6.0)
		assert(math.log(8, 2) == 3.0)
		assert(math.log(1024, 2) == 10.0)
		assert(math.log(10, nil) == math.log(10))
		assert(math.atan(1, nil) == math.atan(1))
		return math.atan(1, nil)
	`)
	value, ok := result.First().AsFloat()
	require.True(t, ok)
	assert.InDelta(t, math.Pi/4, value, 1e-12)
}

func TestStringToNumberCPUQuota(t *testing.T) {
	calls := []string{
		`return function(s) return math.abs(s) end`,
		`return function(s) return math.sin(s) end`,
		`return function(s) return math.floor(s) end`,
		`return function(s) return math.ceil(s) end`,
		`return function(s) return math.fmod(s, 3) end`,
		`return function(s) return math.modf(s) end`,
		`return function(s) return math.log(s) end`,
		`return function(s) return math.atan(1, s) end`,
		`return function(s) return math.tointeger(s) end`,
		`return function(s) return math.ult(s, 10) end`,
		`return function(s) return math.ldexp(1, s) end`,
		`return function(s) return math.random(s) end`,
		`return function(s) return math.random(1, s) end`,
		`return function(s) return math.randomseed(s) end`,
		`return function(s) return math.randomseed(1, s) end`,
	}

	paddedNumber := strings.Repeat(" ", 64*500) + "5"

	for _, source := range calls {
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

		_, err = vm.Call(chunk, luascript.CallOptions{}, luascript.String(paddedNumber))
		require.ErrorIs(t, err, luascript.ErrExecutionLimitExceeded, "expected CPU quota exceeded for %s", source)
	}
}

func TestDegRadOverflowAndAbsStringType(t *testing.T) {
	result := evalLua(t, `
		-- Large inputs must not prematurely overflow intermediate products.
		local d = math.deg(1e306)
		assert(d < math.huge and d > 5e307, "unexpected math.deg(1e306): " .. tostring(d))

		local r = math.rad(1e308)
		assert(r < math.huge and r > 1e306, "unexpected math.rad(1e308): " .. tostring(r))

		-- math.abs preserves integer type only for integer inputs; numeric strings become float.
		assert(math.abs(-5) == 5 and math.type(math.abs(-5)) == "integer")
		assert(math.abs(math.mininteger) == math.mininteger and math.type(math.abs(math.mininteger)) == "integer")
		assert(math.abs(-5.0) == 5.0 and math.type(math.abs(-5.0)) == "float")
		assert(math.abs("-5") == 5.0 and math.type(math.abs("-5")) == "float")
		assert(math.abs("-5.5") == 5.5 and math.type(math.abs("-5.5")) == "float")
		return true
	`)
	ok, valid := result.First().AsBool()
	require.True(t, valid)
	assert.True(t, ok)
}

func TestRandomAndRandomSeedSemantics(t *testing.T) {
	result := evalLua(t, `
		-- 0-arg returns float in [0, 1)
		for _ = 1, 20 do
			local value = math.random()
			assert(math.type(value) == "float")
			assert(value >= 0.0 and value < 1.0)
		end

		-- math.random(0) returns an all-bits integer
		local seenNegative = false
		local seenPositive = false
		for _ = 1, 64 do
			local value = math.random(0)
			assert(math.type(value) == "integer")
			if value < 0 then seenNegative = true end
			if value > 0 then seenPositive = true end
		end
		assert(seenNegative and seenPositive)

		-- 1-arg and 2-arg integer ranges, including boundaries and coercion
		assert(math.random(1) == 1 and math.type(math.random(1)) == "integer")
		assert(math.random(7, 7) == 7)
		assert(math.random(-5, -5) == -5)
		assert(math.random(math.mininteger, math.mininteger) == math.mininteger)
		assert(math.random(math.maxinteger, math.maxinteger) == math.maxinteger)
		for _ = 1, 30 do
			local die = math.random(6)
			assert(math.type(die) == "integer" and die >= 1 and die <= 6)
			local neg = math.random(-10, -5)
			assert(math.type(neg) == "integer" and neg >= -10 and neg <= -5)
			local coerced = math.random("1", "6")
			assert(math.type(coerced) == "integer" and coerced >= 1 and coerced <= 6)
		end

		-- Full int64 range does not overflow
		local fullRange = math.random(math.mininteger, math.maxinteger)
		assert(math.type(fullRange) == "integer")

		-- randomseed(x, y) and randomseed(x) / randomseed(x, nil)
		local s1, s2 = math.randomseed(42)
		assert(s1 == 42 and s2 == 0)
		local firstA, firstB = math.random(0), math.random()
		local s3, s4 = math.randomseed(42, nil)
		assert(s3 == 42 and s4 == 0)
		assert(math.random(0) == firstA and math.random() == firstB)
		local s5, s6 = math.randomseed(42, 0)
		assert(s5 == 42 and s6 == 0)
		assert(math.random(0) == firstA and math.random() == firstB)

		-- randomseed() with no arguments deterministically derives a new seed pair
		math.randomseed(7, 11)
		local auto1A, auto1B = math.randomseed()
		local afterAuto1 = math.random(0)
		local auto2A, auto2B = math.randomseed()
		assert(auto1A ~= auto2A or auto1B ~= auto2B)
		-- Replaying the returned seed reproduces the exact stream
		math.randomseed(auto1A, auto1B)
		assert(math.random(0) == afterAuto1)

		return true
	`)
	ok, valid := result.First().AsBool()
	require.True(t, valid)
	assert.True(t, ok)

	assert.Contains(t, evalLuaError(t, `return math.random(-1)`).Error(), "interval is empty")
	assert.Contains(t, evalLuaError(t, `return math.random(5, 4)`).Error(), "interval is empty")
	assert.Contains(t, evalLuaError(t, `return math.random(1, 2, 3)`).Error(), "wrong number of arguments")
	assert.Contains(t, evalLuaError(t, `return math.random(nil)`).Error(), "#1 must be an integer")
	assert.Contains(t, evalLuaError(t, `return math.random(1.5)`).Error(), "#1 must be an integer")
	assert.Contains(t, evalLuaError(t, `return math.random(1, nil)`).Error(), "#2 must be an integer")
	assert.Contains(t, evalLuaError(t, `return math.randomseed(nil)`).Error(), "#1 must be an integer")
	assert.Contains(t, evalLuaError(t, `return math.randomseed("bad")`).Error(), "#1 must be an integer")
	assert.Contains(t, evalLuaError(t, `return math.randomseed(1, "bad")`).Error(), "#2 must be an integer")
}

func TestRandomGoldenSequences(t *testing.T) {
	result := evalLua(t, `
		-- Default seed (0, 0)
		assert(math.random(0) == 4554719557422691265)
		assert(string.format("%a", math.random()) == "0x1.e0ee2c379aefp-3")
		assert(math.random(6) == 4)
		assert(math.random(1, 20) == 16)

		-- Seed (42, 0)
		local a, b = math.randomseed(42, 0)
		assert(a == 42 and b == 0)
		assert(math.random(0) == -1276290044721465627)
		assert(math.random(0) == 8333941968102511665)
		assert(string.format("%a", math.random()) == "0x1.18011035477f7p-1")
		assert(math.random(100) == 86)
		assert(math.random(-50, 50) == 3)

		-- Two-component seed (123456789, 987654321)
		local c, d = math.randomseed(123456789, 987654321)
		assert(c == 123456789 and d == 987654321)
		assert(math.random(0) == 7873747018508371129)
		assert(math.random(math.mininteger, math.maxinteger) == -6198918427046248800)
		assert(string.format("%a", math.random()) == "0x1.deacbc2dc90c6p-2")

		return true
	`)
	ok, valid := result.First().AsBool()
	require.True(t, valid)
	assert.True(t, ok)
}

func TestRandomQuotaEnforcement(t *testing.T) {
	chunk, err := luascript.Compile("random_quota.lua", []byte(`
		local total = 0
		for i = 1, 1000 do
			total = total + math.random(1, 10)
		end
		return total
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.Limits{
			MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
			MaxExecutionUnits: 250,
			MaxMemoryBytes:    luascript.DefaultMaxMemoryBytes,
		},
	})
	require.NoError(t, err)

	result, err := instance.Eval(chunk, luascript.CallOptions{RandomSeed: 77})
	require.ErrorIs(t, err, luascript.ErrExecutionLimitExceeded)
	assert.Equal(t, uint64(77), result.RandomSeed)
	assert.GreaterOrEqual(t, result.Usage.ExecutionUnits, uint64(250))
}
