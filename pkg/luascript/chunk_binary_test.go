package luascript_test

import (
	"encoding/binary"
	"hash/crc32"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/internal/code"
	"github.com/cafecito-games/luascript/pkg/luascript"
)

func TestChunkMarshalAndLoadRoundTrip(t *testing.T) {
	source := []byte(`
		local function make_adder(base)
			return function(x, y)
				return base + x * y, string.format("sum=%d", base + x * y)
			end
		end
		local add10 = make_adder(10)
		return function(a, b)
			return add10(a, b)
		end
	`)

	compiled, err := luascript.Compile("adder.lua", source, luascript.CompileOptions{
		ReservedGlobal: true,
	})
	require.NoError(t, err)

	data, err := compiled.MarshalBinary()
	require.NoError(t, err)

	loaded, err := luascript.LoadChunk(data)
	require.NoError(t, err)
	require.Equal(t, compiled.Name(), loaded.Name())
	require.Equal(t, compiled.SourceSize(), loaded.SourceSize())

	for _, unchecked := range []bool{false, true} {
		vm1, err := luascript.NewVM(luascript.VMOptions{UncheckedBytecode: unchecked})
		require.NoError(t, err)
		vm2, err := luascript.NewVM(luascript.VMOptions{UncheckedBytecode: unchecked})
		require.NoError(t, err)

		resCompiled, err := vm1.Call(compiled, luascript.CallOptions{}, luascript.Int(3), luascript.Int(7))
		require.NoError(t, err)
		resLoaded, err := vm2.Call(loaded, luascript.CallOptions{}, luascript.Int(3), luascript.Int(7))
		require.NoError(t, err)

		require.Equal(t, resCompiled.Values, resLoaded.Values)
		require.Equal(t, resCompiled.Usage, resLoaded.Usage)
	}
}

func TestChunkMarshalNil(t *testing.T) {
	var chunk *luascript.Chunk
	_, err := chunk.MarshalBinary()
	require.ErrorIs(t, err, luascript.ErrNilChunk)
}

func TestLoadChunkErrorsAndCaps(t *testing.T) {
	compiled, err := luascript.Compile("cap.lua", []byte(`return "hello world", 1 + 2`), luascript.CompileOptions{})
	require.NoError(t, err)

	data, err := compiled.MarshalBinary()
	require.NoError(t, err)

	t.Run("invalid_magic", func(t *testing.T) {
		_, err := luascript.LoadChunk([]byte("return 1"))
		require.ErrorIs(t, err, luascript.ErrInvalidChunk)
	})

	t.Run("version_mismatch", func(t *testing.T) {
		bad := append([]byte(nil), data...)
		binary.BigEndian.PutUint16(bad[6:8], code.BinaryCompilerVersion+1)
		_, err := luascript.LoadChunk(bad)
		require.ErrorIs(t, err, luascript.ErrUnsupportedChunkVersion)
	})

	t.Run("checksum_mismatch", func(t *testing.T) {
		bad := append([]byte(nil), data...)
		bad[len(bad)-6] ^= 0x01
		_, err := luascript.LoadChunk(bad)
		require.ErrorIs(t, err, luascript.ErrInvalidChunk)
	})

	t.Run("negative_options", func(t *testing.T) {
		_, err := luascript.LoadChunkWithOptions(data, luascript.LoadChunkOptions{MaxChunkBytes: -1})
		require.ErrorIs(t, err, luascript.ErrInvalidLimits)
		_, err = luascript.LoadChunkWithOptions(data, luascript.LoadChunkOptions{MaxOpcodes: -1})
		require.ErrorIs(t, err, luascript.ErrInvalidLimits)
		_, err = luascript.LoadChunkWithOptions(data, luascript.LoadChunkOptions{MaxConstants: -1})
		require.ErrorIs(t, err, luascript.ErrInvalidLimits)
		_, err = luascript.LoadChunkWithOptions(data, luascript.LoadChunkOptions{MaxStringBytes: -1})
		require.ErrorIs(t, err, luascript.ErrInvalidLimits)
	})

	t.Run("caps_enforced", func(t *testing.T) {
		_, err := luascript.LoadChunkWithOptions(data, luascript.LoadChunkOptions{MaxChunkBytes: 8})
		require.ErrorIs(t, err, luascript.ErrInvalidChunk)
		_, err = luascript.LoadChunkWithOptions(data, luascript.LoadChunkOptions{MaxOpcodes: 1})
		require.ErrorIs(t, err, luascript.ErrInvalidChunk)
		_, err = luascript.LoadChunkWithOptions(data, luascript.LoadChunkOptions{MaxConstants: 1})
		require.ErrorIs(t, err, luascript.ErrInvalidChunk)
		_, err = luascript.LoadChunkWithOptions(data, luascript.LoadChunkOptions{MaxStringBytes: 4})
		require.ErrorIs(t, err, luascript.ErrInvalidChunk)
	})

	t.Run("verifier_rejects_bad_bytecode_with_valid_crc", func(t *testing.T) {
		badUnit := &code.Unit{
			Source: "bad.lua",
			Code:   []code.Opcode{code.LoadInt16(code.ValueReg(5), 1), code.Call(code.ValueReg(0))},
			Constants: []code.Constant{
				code.Code{Name: "main", StartOffset: 0, EndOffset: 2, RegCount: 2},
			},
		}
		badRaw, err := code.MarshalUnit(code.BinaryMetadata{Name: "bad.lua", SourceSize: 1}, badUnit)
		require.NoError(t, err)

		// Verify CRC is valid, yet LoadChunk must reject it via VerifyUnit.
		require.Equal(t,
			binary.BigEndian.Uint32(badRaw[len(badRaw)-4:]),
			crc32.ChecksumIEEE(badRaw[:len(badRaw)-4]),
		)
		_, err = luascript.LoadChunk(badRaw)
		require.ErrorIs(t, err, luascript.ErrInvalidChunk)
	})
}
