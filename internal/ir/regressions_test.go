package ir

import (
	"math"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/internal/ops"
)

func TestConstantPoolDistinguishesNegativeZeroAndInternsNaN(t *testing.T) {
	pool := NewConstantPool()

	posZero := Float(0)
	negZero := Float(math.Copysign(0, -1))
	nanValue := Float(math.NaN())

	posIdx := pool.GetConstantIndex(posZero)
	negIdx := pool.GetConstantIndex(negZero)
	assert.NotEqual(t, posIdx, negIdx, "+0.0 and -0.0 must have distinct pool entries")
	assert.Equal(t, posIdx, pool.GetConstantIndex(Float(0)))
	assert.Equal(t, negIdx, pool.GetConstantIndex(Float(math.Copysign(0, -1))))

	nanIdx1 := pool.GetConstantIndex(nanValue)
	nanIdx2 := pool.GetConstantIndex(nanValue)
	nanIdx3 := pool.GetConstantIndex(Float(math.NaN()))
	assert.Equal(t, nanIdx1, nanIdx2, "same NaN must intern to a single pool entry")
	assert.Equal(t, nanIdx1, nanIdx3, "identical NaN bit patterns must intern to a single pool entry")

	codeA := &Code{Name: "a"}
	codeB := &Code{Name: "b"}
	codeAIdx1 := pool.GetConstantIndex(codeA)
	codeAIdx2 := pool.GetConstantIndex(codeA)
	assert.Equal(t, codeAIdx1, codeAIdx2)
	assert.NotEqual(t, codeAIdx1, pool.GetConstantIndex(codeB))
}

func TestOperandsResultsAreNotAliased(t *testing.T) {
	const sentinel = Register(9999)

	cases := []struct {
		name  string
		instr Instruction
		check func(t *testing.T, instr Instruction)
	}{
		{
			name:  "Combine",
			instr: Combine{Op: ops.OpAdd, Dst: 1, Lsrc: 2, Rsrc: 3},
			check: func(t *testing.T, instr Instruction) {
				assert.Equal(t, Combine{Op: ops.OpAdd, Dst: 1, Lsrc: 2, Rsrc: 3}, instr)
			},
		},
		{
			name:  "Transform",
			instr: Transform{Op: ops.OpNeg, Dst: 1, Src: 2},
			check: func(t *testing.T, instr Instruction) {
				assert.Equal(t, Transform{Op: ops.OpNeg, Dst: 1, Src: 2}, instr)
			},
		},
		{
			name:  "LoadConst",
			instr: LoadConst{Dst: 1, Kidx: 2},
			check: func(t *testing.T, instr Instruction) {
				assert.Equal(t, LoadConst{Dst: 1, Kidx: 2}, instr)
			},
		},
		{
			name:  "Push",
			instr: Push{Cont: 1, Item: 2},
			check: func(t *testing.T, instr Instruction) {
				assert.Equal(t, Push{Cont: 1, Item: 2}, instr)
			},
		},
		{
			name:  "Jump",
			instr: Jump{Label: 1},
			check: func(t *testing.T, instr Instruction) {
				assert.Equal(t, Jump{Label: 1}, instr)
			},
		},
		{
			name:  "JumpIf",
			instr: JumpIf{Cond: 1, Label: 2},
			check: func(t *testing.T, instr Instruction) {
				assert.Equal(t, JumpIf{Cond: 1, Label: 2}, instr)
			},
		},
		{
			name:  "JumpIfCmp",
			instr: JumpIfCmp{Op: ops.OpEq, Lsrc: 1, Rsrc: 2, Label: 3},
			check: func(t *testing.T, instr Instruction) {
				assert.Equal(t, JumpIfCmp{Op: ops.OpEq, Lsrc: 1, Rsrc: 2, Label: 3}, instr)
			},
		},
		{
			name:  "Call",
			instr: Call{Cont: 1, Args: []Register{2, 3}},
			check: func(t *testing.T, instr Instruction) {
				assert.Equal(t, Call{Cont: 1, Args: []Register{2, 3}}, instr)
			},
		},
		{
			name:  "MkClosure",
			instr: MkClosure{Dst: 1, Code: 0, Upvalues: []Register{2, 3}},
			check: func(t *testing.T, instr Instruction) {
				assert.Equal(t, MkClosure{Dst: 1, Code: 0, Upvalues: []Register{2, 3}}, instr)
			},
		},
		{
			name:  "MkCont",
			instr: MkCont{Dst: 1, Closure: 2},
			check: func(t *testing.T, instr Instruction) {
				assert.Equal(t, MkCont{Dst: 1, Closure: 2}, instr)
			},
		},
		{
			name:  "ClearReg",
			instr: ClearReg{Dst: 1},
			check: func(t *testing.T, instr Instruction) {
				assert.Equal(t, ClearReg{Dst: 1}, instr)
			},
		},
		{
			name:  "Load",
			instr: Load{Dst: 1, Box: 2},
			check: func(t *testing.T, instr Instruction) {
				assert.Equal(t, Load{Dst: 1, Box: 2}, instr)
			},
		},
		{
			name:  "Store",
			instr: Store{Box: 1, Src: 2},
			check: func(t *testing.T, instr Instruction) {
				assert.Equal(t, Store{Box: 1, Src: 2}, instr)
			},
		},
		{
			name:  "NewBox",
			instr: NewBox{Dst: 1},
			check: func(t *testing.T, instr Instruction) {
				assert.Equal(t, NewBox{Dst: 1}, instr)
			},
		},
		{
			name:  "MkTable",
			instr: MkTable{Dst: 1},
			check: func(t *testing.T, instr Instruction) {
				assert.Equal(t, MkTable{Dst: 1}, instr)
			},
		},
		{
			name:  "MkVarargTable",
			instr: MkVarargTable{Dst: 1, Etc: 2},
			check: func(t *testing.T, instr Instruction) {
				assert.Equal(t, MkVarargTable{Dst: 1, Etc: 2}, instr)
			},
		},
		{
			name:  "Lookup",
			instr: Lookup{Dst: 1, Table: 2, Index: 3},
			check: func(t *testing.T, instr Instruction) {
				assert.Equal(t, Lookup{Dst: 1, Table: 2, Index: 3}, instr)
			},
		},
		{
			name:  "LookupK",
			instr: LookupK{Dst: 1, Table: 2, Kidx: 3},
			check: func(t *testing.T, instr Instruction) {
				assert.Equal(t, LookupK{Dst: 1, Table: 2, Kidx: 3}, instr)
			},
		},
		{
			name:  "SetIndex",
			instr: SetIndex{Table: 1, Index: 2, Src: 3},
			check: func(t *testing.T, instr Instruction) {
				assert.Equal(t, SetIndex{Table: 1, Index: 2, Src: 3}, instr)
			},
		},
		{
			name:  "SetIndexK",
			instr: SetIndexK{Table: 1, Kidx: 2, Src: 3},
			check: func(t *testing.T, instr Instruction) {
				assert.Equal(t, SetIndexK{Table: 1, Kidx: 2, Src: 3}, instr)
			},
		},
		{
			name:  "Receive",
			instr: Receive{Dst: []Register{1, 2}},
			check: func(t *testing.T, instr Instruction) {
				assert.Equal(t, Receive{Dst: []Register{1, 2}}, instr)
			},
		},
		{
			name:  "ReceiveEtc",
			instr: ReceiveEtc{Dst: []Register{1, 2}, Etc: 3},
			check: func(t *testing.T, instr Instruction) {
				assert.Equal(t, ReceiveEtc{Dst: []Register{1, 2}, Etc: 3}, instr)
			},
		},
		{
			name:  "EtcLookup",
			instr: EtcLookup{Etc: 1, Dst: 2, Idx: 0},
			check: func(t *testing.T, instr Instruction) {
				assert.Equal(t, EtcLookup{Etc: 1, Dst: 2, Idx: 0}, instr)
			},
		},
		{
			name:  "FillTable",
			instr: FillTable{Etc: 1, Dst: 2, Idx: 0},
			check: func(t *testing.T, instr Instruction) {
				assert.Equal(t, FillTable{Etc: 1, Dst: 2, Idx: 0}, instr)
			},
		},
		{
			name:  "TruncateCloseStack",
			instr: TruncateCloseStack{Height: 1},
			check: func(t *testing.T, instr Instruction) {
				assert.Equal(t, TruncateCloseStack{Height: 1}, instr)
			},
		},
		{
			name:  "PushCloseStack",
			instr: PushCloseStack{Src: 1},
			check: func(t *testing.T, instr Instruction) {
				assert.Equal(t, PushCloseStack{Src: 1}, instr)
			},
		},
		{
			name:  "TakeRegister",
			instr: TakeRegister{Reg: 1},
			check: func(t *testing.T, instr Instruction) {
				assert.Equal(t, TakeRegister{Reg: 1}, instr)
			},
		},
		{
			name:  "ReleaseRegister",
			instr: ReleaseRegister{Reg: 1},
			check: func(t *testing.T, instr Instruction) {
				assert.Equal(t, ReleaseRegister{Reg: 1}, instr)
			},
		},
		{
			name:  "DeclareLabel",
			instr: DeclareLabel{Label: 1},
			check: func(t *testing.T, instr Instruction) {
				assert.Equal(t, DeclareLabel{Label: 1}, instr)
			},
		},
		{
			name:  "PrepForLoop",
			instr: PrepForLoop{Start: 1, Stop: 2, Step: 3, Label: 4},
			check: func(t *testing.T, instr Instruction) {
				assert.Equal(t, PrepForLoop{Start: 1, Stop: 2, Step: 3, Label: 4}, instr)
			},
		},
		{
			name:  "AdvForLoop",
			instr: AdvForLoop{Start: 1, Stop: 2, Step: 3, Label: 4},
			check: func(t *testing.T, instr Instruction) {
				assert.Equal(t, AdvForLoop{Start: 1, Stop: 2, Step: 3, Label: 4}, instr)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reads := tc.instr.Reads()
			writes := tc.instr.Writes()

			readsInto := tc.instr.ReadsInto(nil)
			writesInto := tc.instr.WritesInto(nil)
			assert.Equal(t, reads, readsInto)
			assert.Equal(t, writes, writesInto)

			for i := range reads {
				reads[i] = sentinel
			}
			for i := range writes {
				writes[i] = sentinel
			}
			tc.check(t, tc.instr)
		})
	}
}

func TestOptimiseAllocationBudget(t *testing.T) {
	// Build a representative function with a loop, constant loads, and copies.
	regs := make([]RegData, 10)
	for i := range 4 {
		regs[i] = RegData{IsLocal: true}
	}
	instrs := []Instruction{
		LoadConst{Dst: 4, Kidx: 1},
		Transform{Op: ops.OpId, Dst: 1, Src: 4},
		LoadConst{Dst: 5, Kidx: 2},
		Transform{Op: ops.OpId, Dst: 2, Src: 5},
		LoadConst{Dst: 6, Kidx: 1},
		Transform{Op: ops.OpId, Dst: 3, Src: 6},
		PrepForLoop{Start: 1, Stop: 2, Step: 3, Label: 1},
		DeclareLabel{Label: 0},
		LoadConst{Dst: 7, Kidx: 1},
		Transform{Op: ops.OpId, Dst: 8, Src: 0},
		Combine{Op: ops.OpAdd, Dst: 9, Lsrc: 8, Rsrc: 7},
		Transform{Op: ops.OpId, Dst: 0, Src: 9},
		AdvForLoop{Start: 1, Stop: 2, Step: 3, Label: 0},
		DeclareLabel{Label: 1},
		Push{Cont: 0, Item: 0},
	}
	lines := make([]int, len(instrs))
	consts := []Constant{
		&Code{
			Name:         "fixture",
			Instructions: slices.Clone(instrs),
			Lines:        lines,
			Registers:    regs,
		},
		Int(1),
		Int(100),
	}

	allocs := testing.AllocsPerRun(50, func() {
		out := Optimise(consts, PropagateCopies, HoistConstants, LowerCells)
		require.Len(t, out, len(consts))
	})
	assert.LessOrEqual(t, allocs, float64(160), "IR Optimise allocation budget exceeded")
}
