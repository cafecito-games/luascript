package code

import (
	"encoding/binary"
	"hash/crc32"
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMarshalUnmarshalUnitRoundTrip(t *testing.T) {
	negZero := math.Copysign(0, -1)
	meta := BinaryMetadata{
		Name:           "roundtrip.lua",
		SourceSize:     123,
		ReservedGlobal: true,
	}
	unit := &Unit{
		Source: "roundtrip.lua",
		Code: []Opcode{
			LoadInt16(ValueReg(1), 42),
			Call(ValueReg(0)),
			Call(ValueReg(0)),
		},
		Lines: []int32{1, 5, 2},
		Constants: []Constant{
			Code{
				Name:         "main",
				StartOffset:  0,
				EndOffset:    2,
				UpvalueCount: 1,
				RegCount:     3,
				UpNames:      []string{"_ENV"},
				EntryLoads:   []EntryLoad{{Up: 0, Reg: 1, Box: false}},
			},
			NilType{},
			Bool(false),
			Bool(true),
			Int(-9876543210),
			Float(math.NaN()),
			Float(negZero),
			Float(math.Inf(1)),
			String("hello\x00world\xff"),
			Code{
				Name:         "inner",
				StartOffset:  2,
				EndOffset:    3,
				UpvalueCount: 1,
				RegCount:     2,
				UpNames:      []string{"x"},
				EntryLoads:   []EntryLoad{{Up: 0, Reg: 1, Box: true}},
			},
		},
	}

	raw, err := MarshalUnit(meta, unit)
	require.NoError(t, err)

	gotMeta, gotUnit, err := UnmarshalUnit(raw, BinaryLimits{
		MaxChunkBytes:  64 * 1024,
		MaxOpcodes:     1024,
		MaxConstants:   256,
		MaxStringBytes: 16 * 1024,
	})
	require.NoError(t, err)
	require.Equal(t, meta, gotMeta)
	require.Equal(t, unit.Source, gotUnit.Source)
	require.Equal(t, unit.Code, gotUnit.Code)
	require.Equal(t, unit.Lines, gotUnit.Lines)
	require.Len(t, gotUnit.Constants, len(unit.Constants))

	// Check special floats by bit pattern.
	require.True(t, math.IsNaN(float64(gotUnit.Constants[5].(Float))))
	require.Equal(t, math.Float64bits(negZero), math.Float64bits(float64(gotUnit.Constants[6].(Float))))
	require.True(t, math.IsInf(float64(gotUnit.Constants[7].(Float)), 1))

	// Check remaining constants directly.
	require.Equal(t, unit.Constants[0], gotUnit.Constants[0])
	require.Equal(t, unit.Constants[1], gotUnit.Constants[1])
	require.Equal(t, unit.Constants[2], gotUnit.Constants[2])
	require.Equal(t, unit.Constants[3], gotUnit.Constants[3])
	require.Equal(t, unit.Constants[4], gotUnit.Constants[4])
	require.Equal(t, unit.Constants[8], gotUnit.Constants[8])
	require.Equal(t, unit.Constants[9], gotUnit.Constants[9])
}

func TestUnmarshalUnitRejectsCorruptAndOversizedInputs(t *testing.T) {
	meta := BinaryMetadata{Name: "test.lua", SourceSize: 10}
	unit := &Unit{
		Source: "test.lua",
		Code:   []Opcode{Call(ValueReg(0))},
		Lines:  []int32{1},
		Constants: []Constant{
			Code{Name: "main", StartOffset: 0, EndOffset: 1, RegCount: 1},
			String("abcdef"),
		},
	}
	raw, err := MarshalUnit(meta, unit)
	require.NoError(t, err)

	defaultLimits := BinaryLimits{
		MaxChunkBytes:  64 * 1024,
		MaxOpcodes:     1024,
		MaxConstants:   256,
		MaxStringBytes: 16 * 1024,
	}

	t.Run("bad_magic", func(t *testing.T) {
		bad := append([]byte(nil), raw...)
		bad[0] = 'X'
		_, _, err := UnmarshalUnit(bad, defaultLimits)
		require.ErrorIs(t, err, ErrInvalidMagic)
	})

	t.Run("bad_format_version", func(t *testing.T) {
		bad := append([]byte(nil), raw...)
		binary.BigEndian.PutUint16(bad[4:6], BinaryFormatVersion+1)
		_, _, err := UnmarshalUnit(bad, defaultLimits)
		require.ErrorIs(t, err, ErrUnsupportedVersion)
	})

	t.Run("bad_compiler_version", func(t *testing.T) {
		bad := append([]byte(nil), raw...)
		binary.BigEndian.PutUint16(bad[6:8], BinaryCompilerVersion+1)
		_, _, err := UnmarshalUnit(bad, defaultLimits)
		require.ErrorIs(t, err, ErrUnsupportedVersion)
	})

	t.Run("bad_checksum", func(t *testing.T) {
		bad := append([]byte(nil), raw...)
		bad[len(bad)-5] ^= 0xff
		_, _, err := UnmarshalUnit(bad, defaultLimits)
		require.ErrorIs(t, err, ErrChecksumMismatch)
	})

	t.Run("unknown_flags", func(t *testing.T) {
		bad := append([]byte(nil), raw...)
		binary.BigEndian.PutUint32(bad[8:12], 1<<7)
		crc := crc32.ChecksumIEEE(bad[:len(bad)-4])
		binary.BigEndian.PutUint32(bad[len(bad)-4:], crc)
		_, _, err := UnmarshalUnit(bad, defaultLimits)
		require.ErrorIs(t, err, ErrMalformedChunk)
	})

	t.Run("trailing_bytes", func(t *testing.T) {
		payload := append([]byte(nil), raw[:len(raw)-4]...)
		payload = append(payload, 0x99)
		payload = binary.BigEndian.AppendUint32(payload, crc32.ChecksumIEEE(payload))
		_, _, err := UnmarshalUnit(payload, defaultLimits)
		require.ErrorIs(t, err, ErrMalformedChunk)
	})

	t.Run("truncated", func(t *testing.T) {
		_, _, err := UnmarshalUnit(raw[:10], defaultLimits)
		require.ErrorIs(t, err, ErrMalformedChunk)
	})

	t.Run("cap_chunk_bytes", func(t *testing.T) {
		limits := defaultLimits
		limits.MaxChunkBytes = len(raw) - 1
		_, _, err := UnmarshalUnit(raw, limits)
		require.ErrorIs(t, err, ErrChunkLimitExceeded)
	})

	t.Run("cap_opcodes", func(t *testing.T) {
		limits := defaultLimits
		limits.MaxOpcodes = 1
		unit2 := &Unit{
			Source: "test.lua",
			Code:   []Opcode{Call(ValueReg(0)), Call(ValueReg(0))},
			Constants: []Constant{
				Code{Name: "main", StartOffset: 0, EndOffset: 2, RegCount: 1},
			},
		}
		raw2, err := MarshalUnit(meta, unit2)
		require.NoError(t, err)
		_, _, err = UnmarshalUnit(raw2, limits)
		require.ErrorIs(t, err, ErrChunkLimitExceeded)
	})

	t.Run("cap_constants", func(t *testing.T) {
		limits := defaultLimits
		limits.MaxConstants = 1
		_, _, err := UnmarshalUnit(raw, limits)
		require.ErrorIs(t, err, ErrChunkLimitExceeded)
	})

	t.Run("cap_string_bytes", func(t *testing.T) {
		limits := defaultLimits
		limits.MaxStringBytes = 4
		_, _, err := UnmarshalUnit(raw, limits)
		require.ErrorIs(t, err, ErrChunkLimitExceeded)
	})
}
