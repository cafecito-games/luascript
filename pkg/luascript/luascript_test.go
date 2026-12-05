package luascript_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

func TestDefaultLimitsAreValid(t *testing.T) {
	limits := luascript.DefaultLimits()
	require.NoError(t, limits.Validate())
	assert.Equal(t, luascript.DefaultMaxSourceBytes, limits.MaxSourceBytes)
	assert.Equal(t, luascript.DefaultMaxExecutionUnits, limits.MaxExecutionUnits)
	assert.Equal(t, luascript.DefaultMaxMemoryBytes, limits.MaxMemoryBytes)
}

func TestLimitsValidation(t *testing.T) {
	testCases := []struct {
		name   string
		limits luascript.Limits
	}{
		{
			name: "zero max source bytes",
			limits: luascript.Limits{
				MaxSourceBytes:    0,
				MaxExecutionUnits: 100,
				MaxMemoryBytes:    1024,
			},
		},
		{
			name: "negative max source bytes",
			limits: luascript.Limits{
				MaxSourceBytes:    -1,
				MaxExecutionUnits: 100,
				MaxMemoryBytes:    1024,
			},
		},
		{
			name: "zero max execution units",
			limits: luascript.Limits{
				MaxSourceBytes:    1024,
				MaxExecutionUnits: 0,
				MaxMemoryBytes:    1024,
			},
		},
		{
			name: "zero max memory bytes",
			limits: luascript.Limits{
				MaxSourceBytes:    1024,
				MaxExecutionUnits: 100,
				MaxMemoryBytes:    0,
			},
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			err := testCase.limits.Validate()
			require.ErrorIs(t, err, luascript.ErrInvalidLimits)
		})
	}
}

func TestCompileValidation(t *testing.T) {
	t.Run("empty chunk name", func(t *testing.T) {
		chunk, err := luascript.Compile("", []byte("return 1"), luascript.CompileOptions{})
		assert.Nil(t, chunk)
		require.ErrorIs(t, err, luascript.ErrEmptyChunkName)
	})

	t.Run("negative source size limit", func(t *testing.T) {
		chunk, err := luascript.Compile("test.lua", []byte("return 1"), luascript.CompileOptions{
			MaxSourceBytes: -10,
		})
		assert.Nil(t, chunk)
		require.ErrorIs(t, err, luascript.ErrInvalidLimits)
	})

	t.Run("source exceeds explicit limit", func(t *testing.T) {
		chunk, err := luascript.Compile("test.lua", []byte("return 123456789"), luascript.CompileOptions{
			MaxSourceBytes: 4,
		})
		assert.Nil(t, chunk)
		require.ErrorIs(t, err, luascript.ErrSourceTooLarge)
	})

	t.Run("source exceeds default limit", func(t *testing.T) {
		oversized := make([]byte, luascript.DefaultMaxSourceBytes+1)
		chunk, err := luascript.Compile("big.lua", oversized, luascript.CompileOptions{})
		assert.Nil(t, chunk)
		require.ErrorIs(t, err, luascript.ErrSourceTooLarge)
	})

	t.Run("valid input compiles cleanly", func(t *testing.T) {
		source := []byte("return 'success'")
		chunk, err := luascript.Compile("leaf.lua", source, luascript.CompileOptions{})
		require.NoError(t, err)
		require.NotNil(t, chunk)
		assert.Equal(t, "leaf.lua", chunk.Name())
		assert.Equal(t, len(source), chunk.SourceSize())
	})
}

func TestNewVMAndReset(t *testing.T) {
	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)
	assert.Equal(t, luascript.DefaultLimits(), instance.Limits())

	customLimits := luascript.Limits{
		MaxSourceBytes:    4096,
		MaxExecutionUnits: 5000,
		MaxMemoryBytes:    64 * 1024,
	}
	require.NoError(t, instance.Reset(customLimits))
	assert.Equal(t, customLimits, instance.Limits())

	err = instance.Reset(luascript.Limits{})
	require.ErrorIs(t, err, luascript.ErrInvalidLimits)
	assert.Equal(t, customLimits, instance.Limits())

	_, err = instance.Eval(nil, luascript.CallOptions{})
	require.ErrorIs(t, err, luascript.ErrNilChunk)

	_, err = instance.Call(nil, luascript.CallOptions{})
	require.ErrorIs(t, err, luascript.ErrNilChunk)

	// Copying an initialized VM by value must remain comparable and preserve Eval and Call results.
	stored := *instance
	if any(stored) != any(*instance) || stored != *instance {
		t.Fatal("expected copied VM value to compare equal to original")
	}
	evalChunk, err := luascript.Compile("stored_eval.lua", []byte("return base + 40"), luascript.CompileOptions{})
	require.NoError(t, err)
	evalRes, err := stored.Eval(evalChunk, luascript.CallOptions{
		Globals: map[string]luascript.Value{"base": luascript.Int(2)},
	})
	require.NoError(t, err)
	evalVal, ok := evalRes.First().AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(42), evalVal)

	callChunk, err := luascript.Compile("stored_call.lua", []byte("return function(x) return x + 1 end"), luascript.CompileOptions{})
	require.NoError(t, err)
	callRes, err := stored.Call(callChunk, luascript.CallOptions{}, luascript.Int(41))
	require.NoError(t, err)
	callVal, ok := callRes.First().AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(42), callVal)

	// Resetting through a value copy updates the shared machine's limits used for env sizing.
	tightVM, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.Limits{
			MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
			MaxExecutionUnits: 100,
			MaxMemoryBytes:    70_000,
		},
	})
	require.NoError(t, err)
	copiedVM := *tightVM
	require.NoError(t, copiedVM.Reset(luascript.Limits{
		MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
		MaxExecutionUnits: 10_000,
		MaxMemoryBytes:    70_000,
	}))
	oneChunk, err := luascript.Compile("one.lua", []byte("return 1"), luascript.CompileOptions{})
	require.NoError(t, err)
	manyGlobals := make(map[string]luascript.Value, 1_000)
	for index := range 1_000 {
		manyGlobals[fmt.Sprintf("g%04d", index)] = luascript.Int(int64(index))
	}
	resAfterReset, err := tightVM.Eval(oneChunk, luascript.CallOptions{Globals: manyGlobals})
	require.NoError(t, err)
	oneVal, ok := resAfterReset.First().AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(1), oneVal)
}

func TestErrorFormatting(t *testing.T) {
	withLineAndColumn := &luascript.CompileError{
		ChunkName: "retreat.lua",
		Line:      12,
		Column:    4,
		Message:   "unexpected symbol",
	}
	assert.Equal(t, "retreat.lua:12:4: unexpected symbol", withLineAndColumn.Error())

	withLineOnly := &luascript.CompileError{
		ChunkName: "retreat.lua",
		Line:      12,
		Message:   "unexpected symbol",
	}
	assert.Equal(t, "retreat.lua:12: unexpected symbol", withLineOnly.Error())

	withoutLocation := &luascript.CompileError{
		ChunkName: "retreat.lua",
		Message:   "too many constants",
	}
	assert.Equal(t, "retreat.lua: too many constants", withoutLocation.Error())

	runtimeErr := &luascript.RuntimeError{
		Message:   "attempt to index nil",
		Traceback: "in function leaf (retreat.lua:5)",
	}
	assert.Equal(t, "attempt to index nil\nin function leaf (retreat.lua:5)", runtimeErr.Error())

	positional := &luascript.RuntimeError{"callback failed", ""}
	assert.Equal(t, "callback failed", positional.Error())
}
