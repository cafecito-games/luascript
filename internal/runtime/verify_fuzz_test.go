package runtime

import (
	"encoding/binary"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/cafecito-games/luascript/internal/code"
)

func decodeFuzzUnit(data []byte) (*code.Unit, bool) {
	if len(data) < 6 {
		return nil, false
	}
	pos := 0
	nextByte := func() byte {
		if pos >= len(data) {
			return 0
		}
		b := data[pos]
		pos++
		return b
	}
	nextUint32 := func() uint32 {
		if pos+4 > len(data) {
			var buf [4]byte
			copy(buf[:], data[pos:])
			pos = len(data)
			return binary.LittleEndian.Uint32(buf[:])
		}
		v := binary.LittleEndian.Uint32(data[pos : pos+4])
		pos += 4
		return v
	}

	opCount := int(nextByte()%32) + 1
	constCount := int(nextByte()%8) + 1
	hasLines := nextByte()&1 == 1
	linesDelta := int(int8(nextByte()))

	regCount := int16(nextByte() % 16)
	upvalueCount := int16(nextByte() % 4)
	entryLoadCount := int(nextByte() % 4)

	var entryLoads []code.EntryLoad
	for range entryLoadCount {
		entryLoads = append(entryLoads, code.EntryLoad{
			Up:  nextByte() % 4,
			Reg: nextByte() % 16,
			Box: nextByte()&1 == 1,
		})
	}

	opcodes := make([]code.Opcode, opCount)
	for i := range opcodes {
		opcodes[i] = code.Opcode(nextUint32())
	}

	var lines []int32
	if hasLines {
		n := min(max(opCount+linesDelta, 0), 64)
		lines = make([]int32, n)
		for i := range lines {
			lines[i] = int32(i + 1)
		}
	}

	constants := make([]code.Constant, constCount)
	upNames := make([]string, max(0, int(upvalueCount)))
	for i := range upNames {
		upNames[i] = fmt.Sprintf("u%d", i)
	}
	constants[0] = code.Code{
		Name:         "fuzz_main",
		StartOffset:  0,
		EndOffset:    uint(opCount),
		UpvalueCount: upvalueCount,
		RegCount:     regCount,
		UpNames:      upNames,
		EntryLoads:   entryLoads,
	}

	for i := 1; i < constCount; i++ {
		switch nextByte() % 6 {
		case 0:
			constants[i] = code.NilType{}
		case 1:
			constants[i] = code.Bool(nextByte()&1 == 1)
		case 2:
			constants[i] = code.Int(int64(int32(nextUint32())))
		case 3:
			constants[i] = code.Float(float64(int32(nextUint32())) / 10.0)
		case 4:
			constants[i] = code.String(fmt.Sprintf("k%d", i))
		case 5:
			subStart := uint(nextByte()) % uint(opCount+1)
			subEnd := subStart + uint(nextByte())%uint(opCount-int(subStart)+1)
			subUp := int16(nextByte() % 3)
			subUpNames := make([]string, subUp)
			for j := range subUpNames {
				subUpNames[j] = fmt.Sprintf("su%d", j)
			}
			constants[i] = code.Code{
				Name:         fmt.Sprintf("fuzz_sub_%d", i),
				StartOffset:  subStart,
				EndOffset:    subEnd,
				UpvalueCount: subUp,
				RegCount:     int16(nextByte() % 8),
				UpNames:      subUpNames,
			}
		}
	}

	return &code.Unit{
		Source:    "fuzz",
		Code:      opcodes,
		Lines:     lines,
		Constants: constants,
	}, true
}

type fuzzRunOutcome struct {
	errMsg   string
	panicMsg string
	cpuUsed  uint64
	memUsed  uint64
}

func runVerifiedUnit(unit *code.Unit, unchecked bool) (outcome fuzzRunOutcome) {
	var opts []RuntimeOption
	if unchecked {
		opts = append(opts, WithUncheckedBytecode())
	}
	r := New(io.Discard, opts...)
	defer func() {
		if rec := recover(); rec != nil {
			outcome.panicMsg = fmt.Sprint(rec)
		}
	}()

	clos := r.LoadLuaUnit(unit, TableValue(r.GlobalEnv()))
	for clos.upvalueIndex < len(clos.Upvalues) {
		clos.AddUpvalue(NewCell(NilValue))
	}

	ctx, err := r.MainThread().CallContext(RuntimeContextDef{
		HardLimits: RuntimeResources{
			Cpu:    2000,
			Memory: 32 * 1024,
		},
	}, func() error {
		term := NewTermination(nil, nil, nil)
		return Call(r.MainThread(), FunctionValue(clos), nil, term)
	})
	if ctx != nil {
		used := ctx.UsedResources()
		outcome.cpuUsed = used.Cpu
		outcome.memUsed = used.Memory
	}
	if err != nil {
		outcome.errMsg = err.Error()
	}
	return outcome
}

func isBoundsPanic(panicMsg string) bool {
	return strings.Contains(panicMsg, "index out of range") ||
		strings.Contains(panicMsg, "slice bounds out of range")
}

func FuzzVerify(f *testing.F) {
	// Seed with simple valid bytecode: return immediately (Call r0).
	var seed1 [16]byte
	seed1[0] = 0 // 1 opcode
	seed1[1] = 0 // 1 constant
	seed1[4] = 2 // 2 registers
	binary.LittleEndian.PutUint32(seed1[7:11], uint32(code.Call(code.ValueReg(0))))
	f.Add(seed1[:])

	// Seed with arithmetic + return.
	var seed2 [24]byte
	seed2[0] = 2 // 3 opcodes
	seed2[1] = 1 // 2 constants
	seed2[4] = 4 // 4 registers
	binary.LittleEndian.PutUint32(seed2[7:11], uint32(code.LoadInt16(code.ValueReg(1), 7)))
	binary.LittleEndian.PutUint32(seed2[11:15], uint32(code.Combine(code.OpAdd, code.ValueReg(2), code.ValueReg(1), code.ValueReg(1))))
	binary.LittleEndian.PutUint32(seed2[15:19], uint32(code.Call(code.ValueReg(0))))
	f.Add(seed2[:])

	f.Fuzz(func(t *testing.T, data []byte) {
		unit, ok := decodeFuzzUnit(data)
		if !ok {
			return
		}
		if err := VerifyUnit(unit); err != nil {
			return
		}

		checked := runVerifiedUnit(unit, false)
		unchecked := runVerifiedUnit(unit, true)

		if isBoundsPanic(checked.panicMsg) {
			t.Fatalf("verified unit caused bounds panic in checked mode: %s", checked.panicMsg)
		}
		if isBoundsPanic(unchecked.panicMsg) {
			t.Fatalf("verified unit caused bounds panic in unchecked mode: %s", unchecked.panicMsg)
		}
		if checked != unchecked {
			t.Fatalf("checked vs unchecked mismatch:\n  checked:   %+v\n  unchecked: %+v", checked, unchecked)
		}
	})
}
