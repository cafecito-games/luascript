package luascript

import (
	"errors"
	"fmt"

	"github.com/cafecito-games/luascript/internal/code"
	"github.com/cafecito-games/luascript/internal/compiler"
	rt "github.com/cafecito-games/luascript/internal/runtime"
)

// LoadChunkOptions bounds deserialization of a binary Chunk.
// Zero values use the corresponding DefaultMaxChunk* constants.
type LoadChunkOptions struct {
	// MaxChunkBytes caps the total input byte length. Zero uses DefaultMaxChunkBytes.
	MaxChunkBytes int
	// MaxOpcodes caps the decoded opcode slice length. Zero uses DefaultMaxChunkOpcodes.
	MaxOpcodes int
	// MaxConstants caps the decoded constant pool length. Zero uses DefaultMaxChunkConstants.
	MaxConstants int
	// MaxStringBytes caps cumulative decoded string bytes across names, source, and constants.
	// Zero uses DefaultMaxChunkStringBytes.
	MaxStringBytes int
}

// MarshalBinary encodes chunk into a versioned binary representation with a
// trailing CRC-32 checksum.
func (chunk *Chunk) MarshalBinary() ([]byte, error) {
	if chunk == nil || chunk.unit == nil {
		return nil, ErrNilChunk
	}
	return code.MarshalUnit(code.BinaryMetadata{
		Name:           chunk.unit.Name,
		SourceSize:     chunk.unit.SourceSize,
		ReservedGlobal: chunk.unit.ReservedGlobal,
	}, chunk.unit.Code)
}

// LoadChunk decodes and verifies a binary chunk using default LoadChunkOptions.
// Chunks loaded from binary data always execute on the bounds-checked run loop.
func LoadChunk(data []byte) (*Chunk, error) {
	return LoadChunkWithOptions(data, LoadChunkOptions{})
}

// LoadChunkWithOptions decodes and verifies a binary chunk using explicit caps.
// Bytecode verification runs unconditionally before returning a Chunk, and the
// returned Chunk is marked FromBinary so it always runs in bounds-checked mode.
func LoadChunkWithOptions(data []byte, options LoadChunkOptions) (*Chunk, error) {
	if options.MaxChunkBytes < 0 {
		return nil, fmt.Errorf("%w: MaxChunkBytes must not be negative", ErrInvalidLimits)
	}
	if options.MaxOpcodes < 0 {
		return nil, fmt.Errorf("%w: MaxOpcodes must not be negative", ErrInvalidLimits)
	}
	if options.MaxConstants < 0 {
		return nil, fmt.Errorf("%w: MaxConstants must not be negative", ErrInvalidLimits)
	}
	if options.MaxStringBytes < 0 {
		return nil, fmt.Errorf("%w: MaxStringBytes must not be negative", ErrInvalidLimits)
	}

	limits := code.BinaryLimits{
		MaxChunkBytes:  options.MaxChunkBytes,
		MaxOpcodes:     options.MaxOpcodes,
		MaxConstants:   options.MaxConstants,
		MaxStringBytes: options.MaxStringBytes,
	}
	if limits.MaxChunkBytes == 0 {
		limits.MaxChunkBytes = DefaultMaxChunkBytes
	}
	if limits.MaxOpcodes == 0 {
		limits.MaxOpcodes = DefaultMaxChunkOpcodes
	}
	if limits.MaxConstants == 0 {
		limits.MaxConstants = DefaultMaxChunkConstants
	}
	if limits.MaxStringBytes == 0 {
		limits.MaxStringBytes = DefaultMaxChunkStringBytes
	}

	meta, codeUnit, err := code.UnmarshalUnit(data, limits)
	if err != nil {
		if errors.Is(err, code.ErrUnsupportedVersion) {
			return nil, fmt.Errorf("%w: %v", ErrUnsupportedChunkVersion, err)
		}
		return nil, fmt.Errorf("%w: %v", ErrInvalidChunk, err)
	}

	if err := rt.VerifyUnit(codeUnit); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidChunk, err)
	}

	return &Chunk{
		unit: &compiler.Unit{
			Name:           meta.Name,
			SourceSize:     meta.SourceSize,
			Code:           codeUnit,
			FromBinary:     true,
			ReservedGlobal: meta.ReservedGlobal,
		},
	}, nil
}
