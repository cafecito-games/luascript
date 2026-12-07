package runtime

import (
	"fmt"
	"unsafe"

	"github.com/cafecito-games/luascript/internal/code"
)

// Code represents the code for a Lua function together with all the constants
// that this function uses.  It can be turned into a closure by adding upvalues.
type Code struct {
	id           uint64
	contentHash  uint64
	source, name string
	code         []code.Opcode
	lines        []int32
	consts       []Value
	UpvalueCount int16
	UpNames      []string
	RegCount     int16

	// entryLoads are the upvalues put in registers when a frame is made
	// (code.EntryLoad).
	entryLoads []code.EntryLoad

	// regClass and regSize are the register pool's class and slice size
	// for RegCount registers, worked out once rather than at every call.
	regClass, regSize int

	// frameMem is the accounted byte cost of a LuaCont frame for this function
	// (LuaCont struct plus RegCount register slots), precomputed once.
	frameMem uint64

	// slotCache holds a hint for each constant-key table access in the
	// code, by opcode position, which the access reads and updates.  See
	// slotcache.go.
	slotCache []lookupHint

	// fromBinary marks code deserialized from external binary chunks.
	// Deserialized code always runs on the bounds-checked run loop.
	fromBinary bool

	// statelessTarget is populated for top-level chunks whose bytecode strictly
	// constructs and returns a single closure with at most _ENV as an upvalue.
	statelessTarget *StatelessCallTarget
}

func (c *Code) objectID() uint64 {
	return c.id
}

// CodeLen returns the number of bytecode opcodes in this function.
func (c *Code) CodeLen() int {
	return len(c.code)
}

// ConstCount returns the number of constants in this function's constant pool.
func (c *Code) ConstCount() int {
	return len(c.consts)
}

func (c *Code) hashKey() uint64 {
	if c == nil {
		return 0
	}
	if c.contentHash != 0 {
		return c.contentHash
	}
	return c.id
}

func computeCodeHash(name string, constIdx int, startOffset, endOffset uint, ops []code.Opcode, regCount, upvalueCount int16) uint64 {
	h := hashStringBytes(name) + 0x9e3779b97f4a7c15
	h = mixUint64(h ^ uint64(constIdx))
	h = mixUint64(h ^ uint64(startOffset))
	h = mixUint64(h ^ uint64(endOffset))
	h = mixUint64(h ^ (uint64(uint16(regCount))<<16 | uint64(uint16(upvalueCount))))
	for _, op := range ops {
		h = mixUint64(h ^ uint64(op))
	}
	if h == 0 {
		return 1
	}
	return h
}

func mixUint64(x uint64) uint64 {
	x ^= x >> 33
	x *= 0xff51afd7ed558ccd
	x ^= x >> 33
	x *= 0xc4ceb9fe1a85ec53
	x ^= x >> 33
	return x
}

// RefactorConsts returns an equivalent *Code this consts "refactored", which
// means that the consts are slimmed down to only contains the constants
// required for the function.
func (r *Runtime) RefactorCodeConsts(c *Code) *Code {
	r.RequireArrSize(unsafe.Sizeof(code.Opcode(0)), len(c.code))
	opcodes := make([]code.Opcode, len(c.code))
	var consts []Value
	constMap := map[code.KIndex]code.KIndex{}

	// Require CPU for the loops below
	r.RequireCPU(2 * uint64(len(c.code)))

	// Constant keys are indexed with 8 bits, so they are numbered first: there
	// are at most 256 distinct ones.  The operand words of calls are register
	// lists, not opcodes, and are skipped in both loops.
	for i := 0; i < len(c.code); i++ {
		op := c.code[i]
		if n := callArgCount(op); n > 0 {
			i += code.ArgWordCount(n)
			continue
		}
		if op.TypePfx() == code.Type8Pfx {
			n := op.GetK8().ToKIndex()
			if _, ok := constMap[n]; !ok {
				constMap[n] = code.KIndexFromInt(len(consts))
				r.RequireSize(unsafe.Sizeof(Value{}))
				consts = append(consts, c.consts[n])
			}
		}
	}

	for i := 0; i < len(c.code); i++ {
		op := c.code[i]
		if n := callArgCount(op); n > 0 {
			words := code.ArgWordCount(n)
			copy(opcodes[i:i+1+words], c.code[i:i+1+words])
			i += words
			continue
		}
		switch op.TypePfx() {
		case code.Type8Pfx:
			n := op.GetK8().ToKIndex()
			op = op.SetK8(code.KIndex8FromInt(int(constMap[n])))
		case code.Type3Pfx:
			unop := op.GetY()
			if unop.LoadsK() {
				// We are loading a constant
				n := op.GetKIndex()
				m, ok := constMap[n]
				if !ok {
					m = code.KIndexFromInt(len(consts))
					constMap[n] = m
					newConst := c.consts[n]
					if unop == code.OpClosureK {
						// It's a closure so we need to refactor its consts
						newConst = CodeValue(r.RefactorCodeConsts(newConst.AsCode()))
					}
					r.RequireSize(unsafe.Sizeof(Value{}))
					consts = append(consts, newConst)
				}
				op = op.SetKIndex(m)
			}
		}
		opcodes[i] = op
	}
	cc := *c
	cc.code = opcodes
	cc.consts = consts
	cc.statelessTarget = nil
	r.RequireArrSize(unsafe.Sizeof(lookupHint{}), len(opcodes))
	cc.slotCache = make([]lookupHint, len(opcodes))
	return &cc
}

// LoadLuaUnit turns a code unit into a closure given an environment env.
func (r *Runtime) LoadLuaUnit(unit *code.Unit, env Value) *Closure {
	return r.LoadLuaUnitWithOrigin(unit, env, false)
}

// LoadLuaUnitWithOrigin turns a code unit into a closure given an environment
// env, marking all loaded Code blocks with fromBinary.
func (r *Runtime) LoadLuaUnitWithOrigin(unit *code.Unit, env Value, fromBinary bool) *Closure {
	if len(unit.Constants) == 0 {
		panic("golua: code unit has no constants")
	}
	r.RequireArrSize(unsafe.Sizeof(Value{}), len(unit.Constants))
	constants := make([]Value, len(unit.Constants))

	// Require memory for all the code at once, rather than in bits in the
	// code.Code case below
	r.RequireArrSize(unsafe.Sizeof(code.Opcode(0)), len(unit.Code))
	r.RequireArrSize(4, len(unit.Lines))

	// Require CPU for the loop below
	r.RequireCPU(uint64(len(unit.Constants)))

	for i, ck := range unit.Constants {
		switch k := ck.(type) {
		case code.Int:
			constants[i] = IntValue(int64(k))
		case code.Float:
			constants[i] = FloatValue(float64(k))
		case code.String:
			// The strings are already accounted for memory-wise
			constants[i] = StringValue(string(k))
		case code.Bool:
			constants[i] = BoolValue(bool(k))
		case code.NilType:
			// Do nothing as constants[i] == nil
		case code.Code:
			if k.StartOffset > k.EndOffset || k.EndOffset > uint(len(unit.Code)) {
				panic(fmt.Sprintf("golua: compiled function %s has out-of-range code offsets [%d:%d] (code len %d)", k.Name, k.StartOffset, k.EndOffset, len(unit.Code)))
			}
			r.RequireSize(unsafe.Sizeof(Code{}))
			var lines []int32
			if unit.Lines != nil {
				if k.EndOffset > uint(len(unit.Lines)) {
					panic(fmt.Sprintf("golua: compiled function %s has out-of-range line offsets [%d:%d] (lines len %d)", k.Name, k.StartOffset, k.EndOffset, len(unit.Lines)))
				}
				lines = unit.Lines[k.StartOffset:k.EndOffset]
			}
			c := &Code{
				id:           r.nextID(),
				contentHash:  computeCodeHash(k.Name, i, k.StartOffset, k.EndOffset, unit.Code[k.StartOffset:k.EndOffset], k.RegCount, k.UpvalueCount),
				source:       unit.Source,
				name:         k.Name,
				code:         unit.Code[k.StartOffset:k.EndOffset],
				lines:        lines,
				consts:       constants,
				UpvalueCount: k.UpvalueCount,
				UpNames:      k.UpNames,
				RegCount:     k.RegCount,
				entryLoads:   k.EntryLoads,
				fromBinary:   fromBinary,
			}
			r.RequireArrSize(unsafe.Sizeof(lookupHint{}), len(c.code))
			c.slotCache = make([]lookupHint, len(c.code))
			c.regClass, c.regSize = poolClass(int(c.RegCount))
			c.frameMem = frameMemBytes(c.RegCount)
			constants[i] = CodeValue(c)
		default:
			panic("Unsupported constant type")
		}
	}
	// Verify every function after all constants (including nested *Code values)
	// are populated so OpClosureK target checks can inspect them.
	for _, ck := range constants {
		if c, ok := ck.TryCode(); ok {
			if err := c.verify(); err != nil {
				panic(fmt.Sprintf("golua: compiled function %s is invalid: %s", c.name, err))
			}
		}
	}
	if err := verifyClosureAcyclicity(constants); err != nil {
		panic(fmt.Sprintf("golua: compiled code unit is invalid: %s", err))
	}
	mainCode, ok := constants[0].TryCode()
	if !ok || mainCode == nil {
		panic("golua: code unit constant 0 is not code")
	}
	mainCode.statelessTarget = detectStatelessCallTarget(mainCode)
	clos := NewClosure(r, mainCode)
	if mainCode.UpvalueCount > 0 {
		clos.AddUpvalue(NewCell(env))
	}
	return clos
}
