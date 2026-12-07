package runtime

import (
	"unsafe"

	"github.com/cafecito-games/luascript/internal/code"
)

// StatelessCallTarget describes a compiled chunk whose body is strictly
// `return function(...) ... end` with no side effects and at most `_ENV`
// captured as an upvalue.
type StatelessCallTarget struct {
	Inner           *Code
	OuterCPU        uint64
	OuterClosureMem uint64
	OuterFrameMem   uint64
	OuterPeakMem    uint64
	NeedsEnvUpvalue bool
}

// StatelessCallTarget returns the pre-verified direct call target if this chunk
// strictly evaluates to `return function(...) ... end` without side effects or
// module-level upvalues beyond `_ENV`, or nil otherwise.
func (c *Code) StatelessCallTarget() *StatelessCallTarget {
	if c == nil {
		return nil
	}
	return c.statelessTarget
}

func closureMemBytes(upvalueCount int16) uint64 {
	mem := uint64(unsafe.Sizeof(Closure{}))
	if upvalueCount > 0 {
		mem += uint64(unsafe.Sizeof(Cell{})) * uint64(upvalueCount)
	}
	return mem
}

func detectStatelessCallTarget(outer *Code) *StatelessCallTarget {
	if outer == nil || len(outer.code) == 0 {
		return nil
	}
	if outer.UpvalueCount < 0 || outer.UpvalueCount > 1 {
		return nil
	}

	var (
		hasEnvReg bool
		envReg    code.Reg
	)
	switch len(outer.entryLoads) {
	case 0:
	case 1:
		load := outer.entryLoads[0]
		if outer.UpvalueCount != 1 || load.Up != 0 || !load.Box || load.Reg == 0 {
			return nil
		}
		hasEnvReg = true
		envReg = code.ValueReg(load.Reg)
	default:
		return nil
	}

	pc := 0
	var outerCPU uint64
	for pc < len(outer.code) {
		op := outer.code[pc]
		if op.HasType1() || op.TypePfx() != code.Type0Pfx {
			break
		}
		dst := op.GetA()
		if dst == code.ValueReg(0) || (hasEnvReg && dst == envReg) {
			return nil
		}
		outerCPU++
		pc++
	}

	if pc >= len(outer.code) {
		return nil
	}
	closureOp := outer.code[pc]
	if closureOp.HasType1() || closureOp.TypePfx() != code.Type3Pfx || closureOp.GetY() != code.OpClosureK {
		return nil
	}
	constantIndex := int(closureOp.GetKIndex())
	if constantIndex < 0 || constantIndex >= len(outer.consts) {
		return nil
	}
	innerCode, ok := outer.consts[constantIndex].TryCode()
	if !ok || innerCode == nil {
		return nil
	}
	outerCPU++
	pc++

	var needsEnvUpvalue bool
	if closureOp.GetF() {
		if closureOp.GetA() != code.ValueReg(0) || innerCode.UpvalueCount != 0 {
			return nil
		}
		if !isTailReturnNoArgs(outer.code, pc) {
			return nil
		}
		outerCPU++
	} else {
		closureReg := closureOp.GetA()
		if closureReg == code.ValueReg(0) || (hasEnvReg && closureReg == envReg) {
			return nil
		}
		switch innerCode.UpvalueCount {
		case 0:
		case 1:
			if !hasEnvReg || pc >= len(outer.code) {
				return nil
			}
			upvalueOp := outer.code[pc]
			if upvalueOp.HasType1() ||
				upvalueOp.TypePfx() != code.Type4Pfx ||
				!upvalueOp.HasType4a() ||
				upvalueOp.GetF() ||
				upvalueOp.GetUnOp() != code.OpUpvalue ||
				upvalueOp.GetA() != closureReg ||
				upvalueOp.GetB() != envReg {
				return nil
			}
			needsEnvUpvalue = true
			outerCPU++
			pc++
		default:
			return nil
		}

		switch {
		case isTailReturnSingleReg(outer.code, pc, closureReg):
			outerCPU++
		case isPushAndTailReturnSingleReg(outer.code, pc, closureReg):
			outerCPU += 2
		default:
			return nil
		}
	}

	outerClosureMem := closureMemBytes(outer.UpvalueCount)
	innerClosureMem := closureMemBytes(innerCode.UpvalueCount)
	outerFrameMem := outer.frameMem
	return &StatelessCallTarget{
		Inner:           innerCode,
		OuterCPU:        outerCPU,
		OuterClosureMem: outerClosureMem,
		OuterFrameMem:   outerFrameMem,
		OuterPeakMem:    outerClosureMem + outerFrameMem + innerClosureMem,
		NeedsEnvUpvalue: needsEnvUpvalue,
	}
}

func isTailReturnNoArgs(opcodes []code.Opcode, pc int) bool {
	if pc >= len(opcodes) {
		return false
	}
	op := opcodes[pc]
	return !op.HasType1() &&
		op.TypePfx() == code.Type5Pfx &&
		op.GetJ() == code.OpCall &&
		op.GetF() &&
		op.GetA() == code.ValueReg(0) &&
		op.GetArgCount() == 0
}

func isTailReturnSingleReg(opcodes []code.Opcode, pc int, reg code.Reg) bool {
	if pc+1 >= len(opcodes) {
		return false
	}
	op := opcodes[pc]
	if op.HasType1() ||
		op.TypePfx() != code.Type5Pfx ||
		op.GetJ() != code.OpCall ||
		!op.GetF() ||
		op.GetA() != code.ValueReg(0) ||
		op.GetArgCount() != 1 {
		return false
	}
	return opcodes[pc+1].GetA() == reg
}

func isPushAndTailReturnSingleReg(opcodes []code.Opcode, pc int, reg code.Reg) bool {
	if pc+1 >= len(opcodes) {
		return false
	}
	pushOp := opcodes[pc]
	if pushOp.HasType1() ||
		pushOp.TypePfx() != code.Type4Pfx ||
		!pushOp.HasType4a() ||
		!pushOp.GetF() ||
		pushOp.GetUnOp() != code.OpId ||
		pushOp.GetA() != code.ValueReg(0) ||
		pushOp.GetB() != reg {
		return false
	}
	return isTailReturnNoArgs(opcodes, pc+1)
}
