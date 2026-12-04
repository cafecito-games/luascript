package runtime

import "github.com/cafecito-games/luascript/internal/code"

// Bounds-checked register, opcode, constant, and lookup-hint accessors used by
// the VM run loop.
func setReg(regs []Value, reg code.Reg, val Value) {
	regs[reg] = val
}

func getReg(regs []Value, reg code.Reg) Value {
	return regs[reg]
}

func opcodeAt(opcodes []code.Opcode, pc int32) code.Opcode {
	return opcodes[pc]
}

func constAt(consts []Value, k uintptr) Value {
	return consts[k]
}

func hintAt(hints []lookupHint, pc int32) *lookupHint {
	return &hints[pc]
}
