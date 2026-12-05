package ircomp

import (
	"math"
	"math/bits"
	"slices"

	"github.com/cafecito-games/luascript/internal/ir"
)

// computeLifetimes gives the code generator the lifetime of every register of
// a function, as TakeRegister and ReleaseRegister instructions placed from
// liveness: the generator gives a register a slot in the frame only between
// its take and its release.  Lifetimes are the generator's business, so any
// markers already in the code are discarded.  Passes over the IR can
// therefore read a register later than before, or make a value live longer,
// without caring for them.
//
// A register's lifetime is a range of instructions, in the order of the
// code: from the first instruction that mentions it to the last, widened to
// every block it is live into or out of.  A value that is live where a loop
// jumps back is live over the whole loop, so its register stays taken from
// before the loop's first block to after its last, whatever the order of the
// jumps.  A register that is written but never read still needs its slot at
// the write.  A register read on some path before any write is live from the
// entry.
//
// An instruction reads its operands before it writes its destination, so a
// register read for the last time by an instruction is released before it,
// and the destination can take its slot: "r2 <- r1 == r2".  A register that
// is live when a block starts holds a value already, so it is taken before
// the block's first instruction releases anything.  In terms of positions, a
// read at instruction i is at 2i, a write at 2i+1, and a register is taken
// over the positions from its first to its last.
//
// Register 0 holds the caller's continuation: the frame puts it there before
// the function starts, and a tail call or tail continuation (Call or MkCont
// with Tail) reads it from the frame without naming it, so it is taken over
// the whole function,
// and first, which gives it slot 0.  Registers that receive upvalues are
// taken by ProcessCode before anything else and left alone here.
func computeLifetimes(c ir.Code) ir.Code {
	hasHints := false
	for _, instr := range c.Instructions {
		switch instr.(type) {
		case ir.TakeRegister, ir.ReleaseRegister:
			hasHints = true
		}
		if hasHints {
			break
		}
	}
	instrs := c.Instructions
	lines := c.Lines
	if hasHints {
		instrs = make([]ir.Instruction, 0, len(c.Instructions))
		lines = make([]int, 0, len(c.Lines))
		for i, instr := range c.Instructions {
			switch instr.(type) {
			case ir.TakeRegister, ir.ReleaseRegister:
				continue
			}
			instrs = append(instrs, instr)
			lines = append(lines, c.Lines[i])
		}
	}

	// first and last are positions: 2i for a read by instruction i, 2i+1
	// for a write, 2·Start for a value live into a block, 2·End-1 for one
	// live out of it.
	n := len(c.Registers)
	first := make([]int, n)
	last := make([]int, n)
	for r := range first {
		first[r], last[r] = math.MaxInt, -1
	}
	at := func(r ir.Register, pos int) {
		first[r] = min(first[r], pos)
		last[r] = max(last[r], pos)
	}
	var opBuf []ir.Register
	for i, instr := range instrs {
		opBuf = instr.ReadsInto(opBuf[:0])
		for _, r := range opBuf {
			at(r, 2*i)
		}
		if m, ok := instr.(ir.MkClosure); ok {
			// The closure is made, then given its upvalues: the boxes are
			// read after the destination is written, so they are live at
			// the write too and cannot share its slot.
			for _, r := range m.Upvalues {
				at(r, 2*i+1)
			}
		}
		opBuf = instr.WritesInto(opBuf[:0])
		for _, r := range opBuf {
			at(r, 2*i+1)
		}
	}
	var g *ir.Graph
	if !hasHints {
		g = c.CFG()
	} else {
		g = (ir.Code{Instructions: instrs}).CFG()
	}
	liveIn, liveOut := g.Liveness(instrs, c.Registers)
	for b, blk := range g.Blocks {
		startPosition := 2 * blk.Start
		for wordIndex, word := range liveIn[b] {
			for word != 0 {
				bit := bits.TrailingZeros64(word)
				at(ir.Register(wordIndex*64+bit), startPosition)
				word &= word - 1
			}
		}
		endPosition := 2*blk.End - 1
		for wordIndex, word := range liveOut[b] {
			for word != 0 {
				bit := bits.TrailingZeros64(word)
				at(ir.Register(wordIndex*64+bit), endPosition)
				word &= word - 1
			}
		}
	}
	if n > 0 {
		first[0], last[0] = 0, 2*len(instrs)-1
	}
	for _, r := range c.UpvalueDests {
		last[r] = -1
	}

	positionCount := 2 * len(instrs)
	takeHead := make([]int, positionCount)
	takeNext := make([]int, n)
	releaseHead := make([]int, positionCount)
	releaseNext := make([]int, n)
	for position := range positionCount {
		takeHead[position] = -1
		releaseHead[position] = -1
	}
	// Prepending in reverse register order keeps each bucket in ascending register order.
	for r := n - 1; r >= 0; r-- {
		if first[r] <= last[r] && first[r] >= 0 && last[r] < positionCount {
			takeNext[r] = takeHead[first[r]]
			takeHead[first[r]] = r
			releaseNext[r] = releaseHead[last[r]]
			releaseHead[last[r]] = r
		}
	}

	out := make([]ir.Instruction, 0, len(instrs)+2*n)
	outLines := make([]int, 0, len(instrs)+2*n)
	emit := func(instr ir.Instruction, line int) {
		out = append(out, instr)
		outLines = append(outLines, line)
	}
	takes := func(position int) {
		for r := takeHead[position]; r >= 0; r = takeNext[r] {
			emit(ir.TakeRegister{Reg: ir.Register(r)}, 0)
		}
	}
	releases := func(position int) {
		for r := releaseHead[position]; r >= 0; r = releaseNext[r] {
			emit(ir.ReleaseRegister{Reg: ir.Register(r)}, 0)
		}
	}
	for i, instr := range instrs {
		takes(2 * i)    // live into the block, or read first
		releases(2 * i) // read for the last time
		takes(2*i + 1)  // written first
		emit(instr, lines[i])
		releases(2*i + 1) // written for the last time, or live out
	}
	c.Instructions = slices.Clip(out)
	c.Lines = slices.Clip(outLines)
	return c
}
