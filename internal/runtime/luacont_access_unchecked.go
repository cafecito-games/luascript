package runtime

import (
	"unsafe"

	"github.com/cafecito-games/luascript/internal/code"
)

// Unchecked register, opcode, constant, and lookup-hint accessors used by
// runLoopUnchecked after Code.verify has proved every index in bounds.
func setRegUnchecked(regs []Value, reg code.Reg, val Value) {
	*(*Value)(unsafe.Add(unsafe.Pointer(unsafe.SliceData(regs)), uintptr(reg)*unsafe.Sizeof(Value{}))) = val
}

func getRegUnchecked(regs []Value, reg code.Reg) Value {
	return *(*Value)(unsafe.Add(unsafe.Pointer(unsafe.SliceData(regs)), uintptr(reg)*unsafe.Sizeof(Value{})))
}

func opcodeAtUnchecked(opcodes []code.Opcode, pc int32) code.Opcode {
	return *(*code.Opcode)(unsafe.Add(unsafe.Pointer(unsafe.SliceData(opcodes)), uintptr(pc)*unsafe.Sizeof(code.Opcode(0))))
}

func constAtUnchecked(consts []Value, k uintptr) Value {
	return *(*Value)(unsafe.Add(unsafe.Pointer(unsafe.SliceData(consts)), k*unsafe.Sizeof(Value{})))
}

func hintAtUnchecked(hints []lookupHint, pc int32) *lookupHint {
	return (*lookupHint)(unsafe.Add(unsafe.Pointer(unsafe.SliceData(hints)), uintptr(pc)*unsafe.Sizeof(lookupHint{})))
}

func jumpAfterUnchecked(opcodes []code.Opcode, pc int32, taken bool) int32 {
	pc++
	if taken {
		return pc + int32(opcodeAtUnchecked(opcodes, pc).GetOffset())
	}
	return pc + 1
}
