package luascript_test

import (
	"cmp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

func TestProfileAttributesHotLine(t *testing.T) {
	source := strings.Join([]string{
		"local text = string.rep('ab', 60)",
		"local count = 0",
		"local function work()",
		"	for i = 1, 10 do",
		"		local replaced = string.gsub(text, 'a', 'A')",
		"		count = count + #replaced",
		"	end",
		"	return count",
		"end",
		"return work()",
	}, "\n")

	chunk, err := luascript.Compile("hot.lua", []byte(source), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	result, err := instance.Eval(chunk, luascript.CallOptions{Profile: true})
	require.NoError(t, err)
	require.NotEmpty(t, result.Profile)

	top := result.Profile[0]
	assert.Equal(t, "hot.lua", top.Source)
	assert.Equal(t, "work", top.Function)
	assert.Equal(t, 5, top.Line)
	assert.Greater(t, top.ExecutionUnits, result.Usage.ExecutionUnits/2, "expected line 5 gsub to dominate execution units")
	assert.Positive(t, top.MemoryBytes)

	// Verify deterministic sort order.
	for i := 1; i < len(result.Profile); i++ {
		prev := result.Profile[i-1]
		curr := result.Profile[i]
		order := cmp.Compare(curr.ExecutionUnits, prev.ExecutionUnits)
		if order == 0 {
			order = cmp.Compare(curr.MemoryBytes, prev.MemoryBytes)
		}
		if order == 0 {
			order = cmp.Compare(prev.Source, curr.Source)
		}
		if order == 0 {
			order = cmp.Compare(prev.Function, curr.Function)
		}
		if order == 0 {
			order = cmp.Compare(prev.Line, curr.Line)
		}
		assert.LessOrEqual(t, order, 0, "profile entries out of deterministic order at index %d", i)
	}
}

func TestProfileZeroDistortionAndDeterminism(t *testing.T) {
	source := strings.Join([]string{
		"return function(n)",
		"	local sum = 0",
		"	local items = {}",
		"	for i = 1, n do",
		"		items[i] = { idx = i, label = 'item_' .. i }",
		"		sum = sum + items[i].idx",
		"	end",
		"	return sum, #items",
		"end",
	}, "\n")

	chunk, err := luascript.Compile("determinism.lua", []byte(source), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	plain, err := instance.Call(chunk, luascript.CallOptions{Profile: false}, luascript.Int(40))
	require.NoError(t, err)
	assert.Nil(t, plain.Profile)

	profiled1, err := instance.Call(chunk, luascript.CallOptions{Profile: true}, luascript.Int(40))
	require.NoError(t, err)
	require.NotEmpty(t, profiled1.Profile)

	profiled2, err := instance.Call(chunk, luascript.CallOptions{Profile: true}, luascript.Int(40))
	require.NoError(t, err)

	// Profiling must not distort metered usage or return values.
	assert.Equal(t, plain.Values, profiled1.Values)
	assert.Equal(t, plain.Usage, profiled1.Usage)
	// Profiling output must be replay-stable.
	assert.Equal(t, profiled1.Profile, profiled2.Profile)

	// Pooled VM isolation: subsequent unprofiled call must not retain hooks or emit profile.
	afterPlain, err := instance.Call(chunk, luascript.CallOptions{Profile: false}, luascript.Int(40))
	require.NoError(t, err)
	assert.Nil(t, afterPlain.Profile)
	assert.Equal(t, plain.Usage, afterPlain.Usage)
}

func TestProfilePopulatedOnBudgetExhaustion(t *testing.T) {
	source := strings.Join([]string{
		"local total = 0",
		"local function burn()",
		"	while true do",
		"		total = total + 1",
		"	end",
		"end",
		"burn()",
	}, "\n")

	chunk, err := luascript.Compile("exhaust.lua", []byte(source), luascript.CompileOptions{})
	require.NoError(t, err)

	limits := luascript.DefaultLimits()
	limits.MaxExecutionUnits = 500
	instance, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
	require.NoError(t, err)

	result, evalErr := instance.Eval(chunk, luascript.CallOptions{Profile: true})
	require.ErrorIs(t, evalErr, luascript.ErrExecutionLimitExceeded)
	require.NotEmpty(t, result.Profile)
	assert.Equal(t, "exhaust.lua", result.Profile[0].Source)
	assert.Equal(t, "burn", result.Profile[0].Function)
	assert.True(t, result.Profile[0].Line >= 3 && result.Profile[0].Line <= 5)
	assert.Positive(t, result.Profile[0].ExecutionUnits)
}

func TestProfileAcrossBudgetRenewal(t *testing.T) {
	source := strings.Join([]string{
		"local total = 0",
		"for round = 1, 3 do",
		"	for i = 1, 20 do",
		"		total = total + i",
		"	end",
		"	renew()",
		"end",
		"return total",
	}, "\n")

	chunk, err := luascript.Compile("renew_profile.lua", []byte(source), luascript.CompileOptions{})
	require.NoError(t, err)

	limits := luascript.DefaultLimits()
	limits.MaxExecutionUnits = 500
	instance, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
	require.NoError(t, err)

	renewFn := luascript.Func("renew", func(call *luascript.HostCall) ([]luascript.Value, error) {
		call.Renew()
		return nil, nil
	})

	result, err := instance.Eval(chunk, luascript.CallOptions{
		Globals: map[string]luascript.Value{"renew": renewFn},
		Profile: true,
	})
	require.NoError(t, err)
	assert.Equal(t, luascript.Int(630), result.First())
	require.NotEmpty(t, result.Profile)
	var attributedUnits uint64
	for _, entry := range result.Profile {
		attributedUnits += entry.ExecutionUnits
	}
	assert.Positive(t, attributedUnits)
	assert.LessOrEqual(t, attributedUnits, result.Usage.ExecutionUnits)
}
