package astcomp

import (
	"fmt"

	"github.com/cafecito-games/luascript/internal/ast"
	"github.com/cafecito-games/luascript/internal/ir"
)

// These methods offer the convenience of not having to calculate the line
// number when emitting instructions.

func (c *compiler) emitInstr(l ast.Locator, instr ir.Instruction) {
	c.Emit(instr, getLine(l))
}

func (c *compiler) emitJump(l ast.Locator, lbl ir.Name) {
	line := getLine(l)
	if !c.EmitJump(lbl, line) {
		for i := len(c.blocks) - 1; i >= 0; i-- {
			frame := &c.blocks[i]
			if labelSeg, ok := frame.laterLabels[lbl]; ok && labelSeg > frame.curSeg {
				localName := frame.segLocals[frame.curSeg+1]
				panic(Error{
					Where:   l,
					Message: fmt.Sprintf("<goto %s> at line %d jumps into the scope of '%s'", lbl, line, localName),
				})
			}
		}
		panic(Error{
			Where:   l,
			Message: fmt.Sprintf("no visible label '%s'", lbl),
		})
	}
}

func (c *compiler) emitLoadConst(l ast.Locator, k ir.Constant, reg ir.Register) {
	ir.EmitConstant(c.CodeBuilder, k, reg, getLine(l))
}

func (c *compiler) emitMove(l ast.Locator, dst, src ir.Register) {
	ir.EmitMove(c.CodeBuilder, dst, src, getLine(l))
}

func getLine(l ast.Locator) int {
	if l != nil {
		locStart := l.Locate().StartPos()
		if locStart != nil {
			return locStart.Line
		}
	}
	return 0
}
