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
