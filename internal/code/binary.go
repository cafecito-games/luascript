package code

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"math"
)

// BinaryMagic is the 4-byte file signature for serialized luascript chunks.
var BinaryMagic = [4]byte{0x1b, 'L', 'S', 'C'}

const (
	// BinaryFormatVersion identifies the wire framing version.
	BinaryFormatVersion uint16 = 1
	// BinaryCompilerVersion identifies the bytecode and Unit layout version.
	BinaryCompilerVersion uint16 = 1

	// FlagReservedGlobal records that the chunk was compiled with ReservedGlobal enabled.
	FlagReservedGlobal uint32 = 1 << 0

	binaryHeaderSize  = 12
	binaryTrailerSize = 4
	maxFunctionItems  = 256

	constTagNil    byte = 0
	constTagBool   byte = 1
	constTagInt    byte = 2
	constTagFloat  byte = 3
	constTagString byte = 4
	constTagCode   byte = 5
)

var (
	// ErrInvalidMagic indicates the input does not start with BinaryMagic.
	ErrInvalidMagic = errors.New("invalid chunk magic")
	// ErrUnsupportedVersion indicates the format or compiler version does not match this build.
	ErrUnsupportedVersion = errors.New("unsupported chunk version")
	// ErrChecksumMismatch indicates the trailing CRC-32 checksum failed.
	ErrChecksumMismatch = errors.New("chunk checksum mismatch")
	// ErrChunkLimitExceeded indicates a serialized chunk exceeded a configured deserialization cap.
	ErrChunkLimitExceeded = errors.New("chunk limit exceeded")
	// ErrMalformedChunk indicates structurally invalid or truncated chunk bytes.
	ErrMalformedChunk = errors.New("malformed chunk")
)

// BinaryLimits bounds deserialization of a binary Unit before slice allocation.
type BinaryLimits struct {
	MaxChunkBytes  int
	MaxOpcodes     int
	MaxConstants   int
	MaxStringBytes int
}

// BinaryMetadata holds chunk-level metadata serialized alongside a code.Unit.
type BinaryMetadata struct {
	Name           string
	SourceSize     int
	ReservedGlobal bool
}

// MarshalUnit serializes meta and unit into the versioned binary wire format
// with a trailing IEEE CRC-32 checksum.
func MarshalUnit(meta BinaryMetadata, unit *Unit) ([]byte, error) {
	if unit == nil {
		return nil, fmt.Errorf("%w: code unit is nil", ErrMalformedChunk)
	}
	if meta.Name == "" {
		return nil, fmt.Errorf("%w: chunk name must not be empty", ErrMalformedChunk)
	}
	if meta.SourceSize < 0 {
		return nil, fmt.Errorf("%w: source size must not be negative", ErrMalformedChunk)
	}
	if len(unit.Lines) != 0 && len(unit.Lines) != len(unit.Code) {
		return nil, fmt.Errorf("%w: line table length %d does not match code length %d", ErrMalformedChunk, len(unit.Lines), len(unit.Code))
	}

	var flags uint32
	if meta.ReservedGlobal {
		flags |= FlagReservedGlobal
	}

	estimated := binaryHeaderSize + binaryTrailerSize + len(meta.Name) + len(unit.Source) + len(unit.Code)*4 + len(unit.Lines)*2 + len(unit.Constants)*8
	buf := make([]byte, binaryHeaderSize, estimated)
	copy(buf[0:4], BinaryMagic[:])
	binary.BigEndian.PutUint16(buf[4:6], BinaryFormatVersion)
	binary.BigEndian.PutUint16(buf[6:8], BinaryCompilerVersion)
	binary.BigEndian.PutUint32(buf[8:12], flags)

	buf = appendString(buf, meta.Name)
	buf = binary.AppendUvarint(buf, uint64(meta.SourceSize))
	buf = appendString(buf, unit.Source)

	buf = binary.AppendUvarint(buf, uint64(len(unit.Code)))
	for _, op := range unit.Code {
		buf = binary.LittleEndian.AppendUint32(buf, uint32(op))
	}

	buf = binary.AppendUvarint(buf, uint64(len(unit.Lines)))
	var prevLine int64
	for _, line := range unit.Lines {
		delta := int64(line) - prevLine
		buf = binary.AppendVarint(buf, delta)
		prevLine = int64(line)
	}

	buf = binary.AppendUvarint(buf, uint64(len(unit.Constants)))
	for i, constant := range unit.Constants {
		switch value := constant.(type) {
		case NilType:
			buf = append(buf, constTagNil)
		case Bool:
			buf = append(buf, constTagBool)
			if value {
				buf = append(buf, 1)
			} else {
				buf = append(buf, 0)
			}
		case Int:
			buf = append(buf, constTagInt)
			buf = binary.LittleEndian.AppendUint64(buf, uint64(value))
		case Float:
			buf = append(buf, constTagFloat)
			buf = binary.LittleEndian.AppendUint64(buf, math.Float64bits(float64(value)))
		case String:
			buf = append(buf, constTagString)
			buf = appendString(buf, string(value))
		case Code:
			if len(value.UpNames) > maxFunctionItems {
				return nil, fmt.Errorf("%w: constant K%d has %d upvalue names", ErrMalformedChunk, i, len(value.UpNames))
			}
			if len(value.EntryLoads) > maxFunctionItems {
				return nil, fmt.Errorf("%w: constant K%d has %d entry loads", ErrMalformedChunk, i, len(value.EntryLoads))
			}
			buf = append(buf, constTagCode)
			buf = appendString(buf, value.Name)
			buf = binary.AppendUvarint(buf, uint64(value.StartOffset))
			buf = binary.AppendUvarint(buf, uint64(value.EndOffset))
			buf = binary.LittleEndian.AppendUint16(buf, uint16(value.UpvalueCount))
			buf = binary.LittleEndian.AppendUint16(buf, uint16(value.RegCount))
			buf = binary.AppendUvarint(buf, uint64(len(value.UpNames)))
			for _, upName := range value.UpNames {
				buf = appendString(buf, upName)
			}
			buf = binary.AppendUvarint(buf, uint64(len(value.EntryLoads)))
			for _, entry := range value.EntryLoads {
				var boxByte byte
				if entry.Box {
					boxByte = 1
				}
				buf = append(buf, entry.Up, entry.Reg, boxByte)
			}
		default:
			return nil, fmt.Errorf("%w: unsupported constant type at K%d", ErrMalformedChunk, i)
		}
	}

	checksum := crc32.ChecksumIEEE(buf)
	buf = binary.BigEndian.AppendUint32(buf, checksum)
	return buf, nil
}

// UnmarshalUnit decodes a binary Unit while enforcing limits before allocating
// slices. Callers must still run runtime.VerifyUnit on the returned Unit.
func UnmarshalUnit(data []byte, limits BinaryLimits) (BinaryMetadata, *Unit, error) {
	if limits.MaxChunkBytes > 0 && len(data) > limits.MaxChunkBytes {
		return BinaryMetadata{}, nil, fmt.Errorf("%w: chunk size %d exceeds limit %d", ErrChunkLimitExceeded, len(data), limits.MaxChunkBytes)
	}
	if len(data) < len(BinaryMagic) || !bytes.Equal(data[:len(BinaryMagic)], BinaryMagic[:]) {
		return BinaryMetadata{}, nil, ErrInvalidMagic
	}
	if len(data) < binaryHeaderSize+binaryTrailerSize {
		return BinaryMetadata{}, nil, fmt.Errorf("%w: truncated header", ErrMalformedChunk)
	}

	formatVersion := binary.BigEndian.Uint16(data[4:6])
	compilerVersion := binary.BigEndian.Uint16(data[6:8])
	if formatVersion != BinaryFormatVersion || compilerVersion != BinaryCompilerVersion {
		return BinaryMetadata{}, nil, fmt.Errorf(
			"%w: format=%d compiler=%d (expected format=%d compiler=%d)",
			ErrUnsupportedVersion,
			formatVersion,
			compilerVersion,
			BinaryFormatVersion,
			BinaryCompilerVersion,
		)
	}

	payloadEnd := len(data) - binaryTrailerSize
	expectedCRC := binary.BigEndian.Uint32(data[payloadEnd:])
	actualCRC := crc32.ChecksumIEEE(data[:payloadEnd])
	if actualCRC != expectedCRC {
		return BinaryMetadata{}, nil, ErrChecksumMismatch
	}

	flags := binary.BigEndian.Uint32(data[8:12])
	if flags&^FlagReservedGlobal != 0 {
		return BinaryMetadata{}, nil, fmt.Errorf("%w: unknown flags 0x%x", ErrMalformedChunk, flags)
	}

	reader := binaryReader{
		data:           data[binaryHeaderSize:payloadEnd],
		maxStringBytes: limits.MaxStringBytes,
	}

	name, err := reader.readString()
	if err != nil {
		return BinaryMetadata{}, nil, err
	}
	if name == "" {
		return BinaryMetadata{}, nil, fmt.Errorf("%w: empty chunk name", ErrMalformedChunk)
	}

	sourceSizeRaw, err := reader.readUvarint()
	if err != nil {
		return BinaryMetadata{}, nil, err
	}
	if sourceSizeRaw > math.MaxInt {
		return BinaryMetadata{}, nil, fmt.Errorf("%w: source size overflows int", ErrMalformedChunk)
	}

	source, err := reader.readString()
	if err != nil {
		return BinaryMetadata{}, nil, err
	}

	codeLenRaw, err := reader.readUvarint()
	if err != nil {
		return BinaryMetadata{}, nil, err
	}
	if limits.MaxOpcodes > 0 && codeLenRaw > uint64(limits.MaxOpcodes) {
		return BinaryMetadata{}, nil, fmt.Errorf("%w: opcode count %d exceeds limit %d", ErrChunkLimitExceeded, codeLenRaw, limits.MaxOpcodes)
	}
	if codeLenRaw > uint64(len(reader.data)/4) {
		return BinaryMetadata{}, nil, fmt.Errorf("%w: truncated code section", ErrMalformedChunk)
	}
	opcodes := make([]Opcode, int(codeLenRaw))
	for i := range opcodes {
		rawOp, err := reader.readUint32LE()
		if err != nil {
			return BinaryMetadata{}, nil, err
		}
		opcodes[i] = Opcode(rawOp)
	}

	linesLenRaw, err := reader.readUvarint()
	if err != nil {
		return BinaryMetadata{}, nil, err
	}
	if linesLenRaw != 0 && linesLenRaw != codeLenRaw {
		return BinaryMetadata{}, nil, fmt.Errorf("%w: line count %d does not match opcode count %d", ErrMalformedChunk, linesLenRaw, codeLenRaw)
	}
	if linesLenRaw > uint64(len(reader.data)) {
		return BinaryMetadata{}, nil, fmt.Errorf("%w: truncated line table", ErrMalformedChunk)
	}
	var lines []int32
	if linesLenRaw > 0 {
		lines = make([]int32, int(linesLenRaw))
		var prevLine int64
		for i := range lines {
			delta, err := reader.readVarint()
			if err != nil {
				return BinaryMetadata{}, nil, err
			}
			lineVal := prevLine + delta
			if lineVal < math.MinInt32 || lineVal > math.MaxInt32 {
				return BinaryMetadata{}, nil, fmt.Errorf("%w: line number out of range", ErrMalformedChunk)
			}
			lines[i] = int32(lineVal)
			prevLine = lineVal
		}
	}

	constsLenRaw, err := reader.readUvarint()
	if err != nil {
		return BinaryMetadata{}, nil, err
	}
	if limits.MaxConstants > 0 && constsLenRaw > uint64(limits.MaxConstants) {
		return BinaryMetadata{}, nil, fmt.Errorf("%w: constant count %d exceeds limit %d", ErrChunkLimitExceeded, constsLenRaw, limits.MaxConstants)
	}
	if constsLenRaw > uint64(len(reader.data)) {
		return BinaryMetadata{}, nil, fmt.Errorf("%w: truncated constant pool", ErrMalformedChunk)
	}
	constants := make([]Constant, int(constsLenRaw))
	for i := range constants {
		tag, err := reader.readByte()
		if err != nil {
			return BinaryMetadata{}, nil, err
		}
		switch tag {
		case constTagNil:
			constants[i] = NilType{}
		case constTagBool:
			val, err := reader.readByte()
			if err != nil {
				return BinaryMetadata{}, nil, err
			}
			switch val {
			case 0:
				constants[i] = Bool(false)
			case 1:
				constants[i] = Bool(true)
			default:
				return BinaryMetadata{}, nil, fmt.Errorf("%w: invalid bool payload 0x%x", ErrMalformedChunk, val)
			}
		case constTagInt:
			raw, err := reader.readUint64LE()
			if err != nil {
				return BinaryMetadata{}, nil, err
			}
			constants[i] = Int(int64(raw))
		case constTagFloat:
			raw, err := reader.readUint64LE()
			if err != nil {
				return BinaryMetadata{}, nil, err
			}
			constants[i] = Float(math.Float64frombits(raw))
		case constTagString:
			text, err := reader.readString()
			if err != nil {
				return BinaryMetadata{}, nil, err
			}
			constants[i] = String(text)
		case constTagCode:
			fnName, err := reader.readString()
			if err != nil {
				return BinaryMetadata{}, nil, err
			}
			startOffset, err := reader.readUvarint()
			if err != nil {
				return BinaryMetadata{}, nil, err
			}
			endOffset, err := reader.readUvarint()
			if err != nil {
				return BinaryMetadata{}, nil, err
			}
			if startOffset > endOffset || endOffset > codeLenRaw {
				return BinaryMetadata{}, nil, fmt.Errorf("%w: function %s span [%d:%d] out of range", ErrMalformedChunk, fnName, startOffset, endOffset)
			}
			upCountRaw, err := reader.readUint16LE()
			if err != nil {
				return BinaryMetadata{}, nil, err
			}
			regCountRaw, err := reader.readUint16LE()
			if err != nil {
				return BinaryMetadata{}, nil, err
			}
			upNamesLen, err := reader.readUvarint()
			if err != nil {
				return BinaryMetadata{}, nil, err
			}
			if upNamesLen > maxFunctionItems {
				return BinaryMetadata{}, nil, fmt.Errorf("%w: upvalue names count %d exceeds %d", ErrMalformedChunk, upNamesLen, maxFunctionItems)
			}
			if upNamesLen > uint64(len(reader.data)) {
				return BinaryMetadata{}, nil, fmt.Errorf("%w: truncated upvalue names", ErrMalformedChunk)
			}
			var upNames []string
			if upNamesLen > 0 {
				upNames = make([]string, int(upNamesLen))
				for j := range upNames {
					upNames[j], err = reader.readString()
					if err != nil {
						return BinaryMetadata{}, nil, err
					}
				}
			}
			entryLoadsLen, err := reader.readUvarint()
			if err != nil {
				return BinaryMetadata{}, nil, err
			}
			if entryLoadsLen > maxFunctionItems {
				return BinaryMetadata{}, nil, fmt.Errorf("%w: entry load count %d exceeds %d", ErrMalformedChunk, entryLoadsLen, maxFunctionItems)
			}
			if entryLoadsLen*3 > uint64(len(reader.data)) {
				return BinaryMetadata{}, nil, fmt.Errorf("%w: truncated entry loads", ErrMalformedChunk)
			}
			var entryLoads []EntryLoad
			if entryLoadsLen > 0 {
				entryLoads = make([]EntryLoad, int(entryLoadsLen))
				for j := range entryLoads {
					upIdx, err := reader.readByte()
					if err != nil {
						return BinaryMetadata{}, nil, err
					}
					regIdx, err := reader.readByte()
					if err != nil {
						return BinaryMetadata{}, nil, err
					}
					boxByte, err := reader.readByte()
					if err != nil {
						return BinaryMetadata{}, nil, err
					}
					if boxByte > 1 {
						return BinaryMetadata{}, nil, fmt.Errorf("%w: invalid entry load box flag 0x%x", ErrMalformedChunk, boxByte)
					}
					entryLoads[j] = EntryLoad{
						Up:  upIdx,
						Reg: regIdx,
						Box: boxByte == 1,
					}
				}
			}
			constants[i] = Code{
				Name:         fnName,
				StartOffset:  uint(startOffset),
				EndOffset:    uint(endOffset),
				UpvalueCount: int16(upCountRaw),
				RegCount:     int16(regCountRaw),
				UpNames:      upNames,
				EntryLoads:   entryLoads,
			}
		default:
			return BinaryMetadata{}, nil, fmt.Errorf("%w: unknown constant tag %d", ErrMalformedChunk, tag)
		}
	}

	if len(reader.data) != 0 {
		return BinaryMetadata{}, nil, fmt.Errorf("%w: %d trailing bytes", ErrMalformedChunk, len(reader.data))
	}

	meta := BinaryMetadata{
		Name:           name,
		SourceSize:     int(sourceSizeRaw),
		ReservedGlobal: flags&FlagReservedGlobal != 0,
	}
	unit := &Unit{
		Source:    source,
		Code:      opcodes,
		Lines:     lines,
		Constants: constants,
	}
	return meta, unit, nil
}

func appendString(buf []byte, s string) []byte {
	buf = binary.AppendUvarint(buf, uint64(len(s)))
	return append(buf, s...)
}

type binaryReader struct {
	data            []byte
	maxStringBytes  int
	usedStringBytes int
}

func (r *binaryReader) readByte() (byte, error) {
	if len(r.data) < 1 {
		return 0, fmt.Errorf("%w: unexpected EOF", ErrMalformedChunk)
	}
	b := r.data[0]
	r.data = r.data[1:]
	return b, nil
}

func (r *binaryReader) readUint16LE() (uint16, error) {
	if len(r.data) < 2 {
		return 0, fmt.Errorf("%w: unexpected EOF", ErrMalformedChunk)
	}
	v := binary.LittleEndian.Uint16(r.data[:2])
	r.data = r.data[2:]
	return v, nil
}

func (r *binaryReader) readUint32LE() (uint32, error) {
	if len(r.data) < 4 {
		return 0, fmt.Errorf("%w: unexpected EOF", ErrMalformedChunk)
	}
	v := binary.LittleEndian.Uint32(r.data[:4])
	r.data = r.data[4:]
	return v, nil
}

func (r *binaryReader) readUint64LE() (uint64, error) {
	if len(r.data) < 8 {
		return 0, fmt.Errorf("%w: unexpected EOF", ErrMalformedChunk)
	}
	v := binary.LittleEndian.Uint64(r.data[:8])
	r.data = r.data[8:]
	return v, nil
}

func (r *binaryReader) readUvarint() (uint64, error) {
	v, n := binary.Uvarint(r.data)
	if n <= 0 {
		return 0, fmt.Errorf("%w: invalid uvarint", ErrMalformedChunk)
	}
	r.data = r.data[n:]
	return v, nil
}

func (r *binaryReader) readVarint() (int64, error) {
	v, n := binary.Varint(r.data)
	if n <= 0 {
		return 0, fmt.Errorf("%w: invalid varint", ErrMalformedChunk)
	}
	r.data = r.data[n:]
	return v, nil
}

func (r *binaryReader) readString() (string, error) {
	length, err := r.readUvarint()
	if err != nil {
		return "", err
	}
	if length > uint64(len(r.data)) {
		return "", fmt.Errorf("%w: string length %d exceeds remaining %d bytes", ErrMalformedChunk, length, len(r.data))
	}
	n := int(length)
	if r.maxStringBytes > 0 && r.usedStringBytes+n > r.maxStringBytes {
		return "", fmt.Errorf("%w: cumulative string bytes exceed limit %d", ErrChunkLimitExceeded, r.maxStringBytes)
	}
	r.usedStringBytes += n
	s := string(r.data[:n])
	r.data = r.data[n:]
	return s, nil
}
