package ircomp

import (
	"errors"
	"fmt"
	"math"

	"github.com/cafecito-games/luascript/internal/code"
	"github.com/cafecito-games/luascript/internal/ir"
)

type ConstantCompiler struct {
	builder       *code.Builder
	constants     []ir.Constant
	constantMap   map[uint]int
	compiledCount int
	queue         []uint
	offset        int
}

var _ ir.ConstantProcessor = (*ConstantCompiler)(nil)

func NewConstantCompiler(constants []ir.Constant, cc *code.Builder) *ConstantCompiler {
	kc := &ConstantCompiler{
		builder:     cc,
		constants:   constants,
		constantMap: make(map[uint]int),
	}
	return kc
}

// ProcessFloat compiles a Float.
func (kc *ConstantCompiler) ProcessFloat(k ir.Float) {
	kc.addCompiled(code.Float(k))
}

// ProcessInt compiles a Int.
func (kc *ConstantCompiler) ProcessInt(k ir.Int) {
	kc.addCompiled(code.Int(k))
}

// ProcessBool compiles a Bool.
func (kc *ConstantCompiler) ProcessBool(k ir.Bool) {
	kc.addCompiled(code.Bool(k))
}

// ProcessString compiles a String.
func (kc *ConstantCompiler) ProcessString(k ir.String) {
	kc.addCompiled(code.String(k))
}

// ProcessNil compiles a Nil.
func (kc *ConstantCompiler) ProcessNil(k ir.NilType) {
	kc.addCompiled(code.NilType{})
}

// ProcessCode compiles a Code.  Register lifetimes are the code generator's
// business: it computes them first, from liveness, whatever markers the code
// may carry.
func (kc *ConstantCompiler) ProcessCode(c ir.Code) {
	if len(c.UpvalueDests) > math.MaxUint8 {
		panic(&CompilationPanic{msg: ErrTooManyUpvalues.Error(), err: ErrTooManyUpvalues})
	}
	c = computeLifetimes(c)
	start := kc.builder.Offset()
	regAllocator := &regAllocator{
		registers:   c.Registers,
		allocations: make([]regAllocation, len(c.Registers)),
		upvalueOf:   map[ir.Register]int{},
		atEntry:     true,
		boxUsed:     boxUses(c),
	}
	// Register 0 holds the caller's continuation and must get slot 0.  The
	// registers that receive an upvalue some opcode uses as a box come next,
	// taken over the whole function: the frame fills them when it is made.
	// A fixed upvalue that is only read needs no register for its box.
	regAllocator.takeRegister(0)
	for i, r := range c.UpvalueDests {
		regAllocator.upvalueOf[r] = i
		if regAllocator.boxUsed[r] {
			regAllocator.takeRegister(r)
		}
	}
	ic := instrCompiler{
		ConstantCompiler: kc,
		regAllocator:     regAllocator,
	}
	for i, instr := range c.Instructions {
		ic.line = c.Lines[i]
		instr.ProcessInstr(ic)
	}
	end := kc.builder.Offset()
	// The upvalues some opcode uses as a box go in their registers when the
	// frame is made; a fixed one that is only read is there as its contents.
	for i, r := range c.UpvalueDests {
		if regAllocator.boxUsed[r] {
			regAllocator.entryLoads = append(regAllocator.entryLoads,
				code.EntryLoad{Up: uint8(i), Reg: regAllocator.codeReg(r).Idx(), Box: true})
		}
	}
	kc.addCompiled(code.Code{
		Name:         c.Name,
		StartOffset:  start,
		EndOffset:    end,
		UpvalueCount: int16(len(c.UpvalueDests)),
		UpNames:      c.UpNames,
		RegCount:     int16(len(regAllocator.regs)),
		EntryLoads:   regAllocator.entryLoads,
	})
}

// boxUses returns the registers some instruction of c uses as a box: the
// box of a Load or Store, an upvalue a MkClosure captures.  A Load of a
// fixed upvalue at the function's entry (before anything but the
// parameters' recv) is not one: the frame does that load (see
// instrCompiler.ProcessLoadInstr).
func boxUses(c ir.Code) map[ir.Register]bool {
	upvalue := map[ir.Register]bool{}
	for _, r := range c.UpvalueDests {
		upvalue[r] = true
	}
	used := map[ir.Register]bool{}
	atEntry := true
	for _, instr := range c.Instructions {
		switch x := instr.(type) {
		case ir.TakeRegister, ir.ReleaseRegister, ir.Receive, ir.ReceiveEtc:
			continue
		case ir.Load:
			if atEntry && upvalue[x.Box] && c.Registers[x.Box].IsFixed {
				continue
			}
			used[x.Box] = true
		case ir.Store:
			used[x.Box] = true
		case ir.MkClosure:
			for _, u := range x.Upvalues {
				used[u] = true
			}
		}
		atEntry = false
	}
	return used
}

func (kc *ConstantCompiler) compileConstant(ki uint) {
	kc.constants[ki].ProcessConstant(kc)
}

func (kc *ConstantCompiler) addCompiled(ck code.Constant) {
	kc.builder.AddConstant(ck)
	kc.compiledCount++
}

func (kc *ConstantCompiler) GetConstant(ki uint) ir.Constant {
	return kc.constants[ki]
}

func (kc *ConstantCompiler) QueueConstant(ki uint) int {
	if cki, ok := kc.constantMap[ki]; ok {
		return cki
	}
	kc.constantMap[ki] = kc.offset
	kc.offset++
	kc.queue = append(kc.queue, ki)
	return kc.offset - 1
}

// DefaultPasses returns the standard IR optimisation passes.
func DefaultPasses() []ir.Pass {
	return []ir.Pass{ir.PropagateCopies, ir.HoistConstants, ir.LowerCells}
}

// CompileUnit optimises constants with the standard IR passes and compiles the
// chunk rooted at mainIndex into a bytecode unit.  Hoisted constants occupy
// registers across whole loops, so if compilation runs out of registers it
// retries without ir.HoistConstants.  Any panic in an IR pass or code
// generation is recovered and returned as a *CompilationPanic error.
func CompileUnit(name string, mainIndex uint, constants []ir.Constant) (*code.Unit, error) {
	return CompileUnitWithPasses(
		name,
		mainIndex,
		constants,
		DefaultPasses(),
		[]ir.Pass{ir.PropagateCopies, ir.LowerCells},
	)
}

// CompileUnitWithPasses optimises constants with passes and compiles the chunk
// rooted at mainIndex.  If compilation fails with ErrNotEnoughRegisters and
// fallbackPasses is non-nil, it retries with fallbackPasses.  Any panic during
// optimisation or code generation is recovered and returned as a
// *CompilationPanic error.
func CompileUnitWithPasses(name string, mainIndex uint, constants []ir.Constant, passes, fallbackPasses []ir.Pass) (*code.Unit, error) {
	unit, err := compileWithPasses(name, mainIndex, constants, passes)
	if errors.Is(err, ErrNotEnoughRegisters) && fallbackPasses != nil {
		unit, err = compileWithPasses(name, mainIndex, constants, fallbackPasses)
	}
	return unit, err
}

func compileWithPasses(name string, mainIndex uint, constants []ir.Constant, passes []ir.Pass) (unit *code.Unit, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = panicToCompilationError(recovered, nil)
		}
	}()
	optimised := ir.Optimise(constants, passes...)
	constantCompiler := NewConstantCompiler(optimised, code.NewBuilder(name))
	constantCompiler.QueueConstant(mainIndex)
	return constantCompiler.CompileQueue()
}

func panicToCompilationError(recovered any, builder *code.Builder) *CompilationPanic {
	cp, ok := recovered.(*CompilationPanic)
	if !ok {
		switch cause := recovered.(type) {
		case error:
			cp = &CompilationPanic{err: cause}
		case string:
			cp = &CompilationPanic{err: errors.New(cause)}
		default:
			cp = &CompilationPanic{err: fmt.Errorf("compilation failed: %v", cause)}
		}
	}
	if builder != nil {
		unit := builder.GetUnit()
		for i := len(unit.Lines) - 1; i >= 0; i-- {
			if line := unit.Lines[i]; line > 0 {
				cp.line = line
				break
			}
		}
	}
	return cp
}

func (kc *ConstantCompiler) CompileQueue() (unit *code.Unit, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = panicToCompilationError(r, kc.builder)
		}
	}()
	for kc.queue != nil {
		queue := kc.queue
		kc.queue = nil
		for _, ki := range queue {
			kc.compileConstant(ki)
			if kc.constantMap[ki] != kc.compiledCount-1 {
				panic("Inconsistent constant indexes :(")
			}
		}
	}
	return kc.builder.GetUnit(), nil
}
