package ircomp

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/internal/code"
	"github.com/cafecito-games/luascript/internal/ir"
)

func compileSingleCode(c ir.Code) (*code.Unit, error) {
	constants := []ir.Constant{&c}
	compiler := NewConstantCompiler(constants, code.NewBuilder("test"))
	compiler.QueueConstant(0)
	return compiler.CompileQueue()
}

func TestTooManyUpvaluesReturnsCompileError(t *testing.T) {
	const upvalueCount = 256
	regs := make([]ir.RegData, upvalueCount+1)
	upvalues := make([]ir.Register, upvalueCount)
	upnames := make([]string, upvalueCount)
	for i := range upvalueCount {
		r := ir.Register(i + 1)
		regs[r].IsCell = true
		upvalues[i] = r
		upnames[i] = "u"
	}
	c := ir.Code{
		Name:         "many_upvalues",
		Instructions: []ir.Instruction{ir.Call{Cont: 0, Tail: true}},
		Lines:        []int{1},
		Registers:    regs,
		UpvalueDests: upvalues,
		UpNames:      upnames,
	}
	_, err := compileSingleCode(c)
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrTooManyUpvalues)
}

func TestEtcLookupAndFillTableOutOfRangeReturnCompileError(t *testing.T) {
	t.Run("etc lookup out of range", func(t *testing.T) {
		c := ir.Code{
			Name: "etc_overflow",
			Instructions: []ir.Instruction{
				ir.ReceiveEtc{Etc: 1},
				ir.EtcLookup{Dst: 2, Etc: 1, Idx: 256},
				ir.Call{Cont: 0, Tail: true},
			},
			Lines:     []int{1, 2, 3},
			Registers: make([]ir.RegData, 3),
		}
		_, err := compileSingleCode(c)
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrEtcLookupIndexOutOfRange)
	})

	t.Run("fill table out of range", func(t *testing.T) {
		c := ir.Code{
			Name: "fill_overflow",
			Instructions: []ir.Instruction{
				ir.ReceiveEtc{Etc: 1},
				ir.MkTable{Dst: 2},
				ir.FillTable{Dst: 2, Etc: 1, Idx: 256},
				ir.Call{Cont: 0, Tail: true},
			},
			Lines:     []int{1, 2, 3, 4},
			Registers: make([]ir.RegData, 3),
		}
		_, err := compileSingleCode(c)
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrFillTableIndexOutOfRange)
	})
}

func TestEntryLoadDoesNotAllocateBoxRegister(t *testing.T) {
	regs := make([]ir.RegData, 3)
	regs[1] = ir.RegData{IsCell: true, IsFixed: true}
	c := ir.Code{
		Name: "entry_load_regs",
		Instructions: []ir.Instruction{
			ir.Load{Dst: 2, Box: 1},
			ir.Call{Cont: 0, Args: []ir.Register{2}, Tail: true},
		},
		Lines:        []int{1, 2},
		Registers:    regs,
		UpvalueDests: []ir.Register{1},
		UpNames:      []string{"u"},
	}
	unit, err := compileSingleCode(c)
	require.NoError(t, err)
	require.Len(t, unit.Constants, 1)
	compiled, ok := unit.Constants[0].(code.Code)
	require.True(t, ok)
	// Slot 0 is caller continuation, slot 1 is Dst (r2); Box (r1) must not allocate a third slot.
	assert.Equal(t, int16(2), compiled.RegCount)
	assert.Equal(t, []code.EntryLoad{{Up: 0, Reg: 1, Box: false}}, compiled.EntryLoads)
}

func TestLabelAndJumpClearAtEntryBeforeLoad(t *testing.T) {
	t.Run("label before load", func(t *testing.T) {
		regs := make([]ir.RegData, 3)
		regs[1] = ir.RegData{IsCell: true, IsFixed: true}
		c := ir.Code{
			Name: "label_then_load",
			Instructions: []ir.Instruction{
				ir.DeclareLabel{Label: 0},
				ir.Load{Dst: 2, Box: 1},
				ir.Call{Cont: 0, Args: []ir.Register{2}, Tail: true},
			},
			Lines:        []int{1, 2, 3},
			Registers:    regs,
			UpvalueDests: []ir.Register{1},
			UpNames:      []string{"u"},
		}
		unit, err := compileSingleCode(c)
		require.NoError(t, err)
		compiled := unit.Constants[0].(code.Code)
		// Load came after a label, so Box must be loaded as a box at entry and Load must emit an opcode.
		assert.Equal(t, []code.EntryLoad{{Up: 0, Reg: 1, Box: true}}, compiled.EntryLoads)
	})

	t.Run("jump before load", func(t *testing.T) {
		regs := make([]ir.RegData, 3)
		regs[1] = ir.RegData{IsCell: true, IsFixed: true}
		c := ir.Code{
			Name: "jump_then_load",
			Instructions: []ir.Instruction{
				ir.Jump{Label: 0},
				ir.Load{Dst: 2, Box: 1},
				ir.DeclareLabel{Label: 0},
				ir.Call{Cont: 0, Tail: true},
			},
			Lines:        []int{1, 2, 3, 4},
			Registers:    regs,
			UpvalueDests: []ir.Register{1},
			UpNames:      []string{"u"},
		}
		unit, err := compileSingleCode(c)
		require.NoError(t, err)
		compiled := unit.Constants[0].(code.Code)
		assert.Equal(t, []code.EntryLoad{{Up: 0, Reg: 1, Box: true}}, compiled.EntryLoads)
	})
}

func TestComputeLifetimesLargeFunction(t *testing.T) {
	const count = 2000
	instrs := make([]ir.Instruction, 0, count+1)
	for i := 1; i < count; i++ {
		instrs = append(instrs, ir.LoadConst{Dst: ir.Register(i)})
	}
	instrs = append(instrs, ir.Call{Cont: 0, Tail: true})
	got := computeLifetimes(testCode(count, nil, nil, instrs...))
	// Each register 1..count-1 gets 1 take + 1 release, plus r0 take + release, plus original instructions.
	assert.Len(t, got.Instructions, len(instrs)+2*count)
	assert.Len(t, got.Lines, len(got.Instructions))
}
