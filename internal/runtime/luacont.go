package runtime

import (
	"errors"
	"fmt"
	"math"
	"unsafe"

	"github.com/cafecito-games/luascript/internal/code"
)

// LuaCont is a Lua continuation, made from a closure, values for registers and
// some state.
type LuaCont struct {
	*Closure
	rt             *Runtime
	registers      []Value
	pc             int32
	acc            []Value
	etcMem         uint64
	running        bool
	closeStackBase int
}

var _ Cont = (*LuaCont)(nil)

func frameMemBytes(regCount int16) uint64 {
	if regCount <= 0 {
		return uint64(unsafe.Sizeof(LuaCont{}))
	}
	return uint64(unsafe.Sizeof(LuaCont{})) + uint64(unsafe.Sizeof(Value{}))*uint64(regCount)
}

// NewLuaCont returns a new LuaCont from a closure and next, a continuation to
// push results into.
func NewLuaCont(t *Thread, clos *Closure, next Cont) *LuaCont {
	if clos.upvalueIndex < len(clos.Upvalues) {
		panic("Closure not ready")
	}
	t.RequireMem(clos.frameMem)
	registers := t.regPool.getIn(clos.regClass, clos.regSize, int(clos.RegCount))
	registers[0] = ContValue(next)
	// The upvalues the function uses: the box of one it may write or
	// capture again, the contents of a fixed one, which cannot change while
	// the function runs, so they are read once, here.
	for _, l := range clos.entryLoads {
		if l.Box {
			registers[l.Reg] = BoxValue(clos.Upvalues[l.Up])
		} else {
			registers[l.Reg] = clos.Upvalues[l.Up].get()
		}
	}
	cont := t.luaContPool.get()
	// A continuation from the pool is all zeros, as release left it, and so
	// is a new one: only the fields that aren't need setting.  Assigning a
	// whole LuaCont would write every field again.
	cont.Closure = clos
	cont.rt = t.Runtime
	cont.registers = registers
	cont.closeStackBase = t.size()
	return cont
}

var (
	emptyStringValue       = StringValue("")
	singleByteStringValues [256]Value
)

func init() {
	for i := range singleByteStringValues {
		singleByteStringValues[i] = StringValue(string([]byte{byte(i)}))
	}
}

func (c *LuaCont) release(r *Runtime) {
	if c.Closure == nil {
		return
	}
	if len(c.acc) > 0 {
		r.ReleaseArrSize(unsafe.Sizeof(Value{}), len(c.acc))
		c.acc = nil
	}
	if c.etcMem > 0 {
		r.ReleaseMem(c.etcMem)
		c.etcMem = 0
	}
	frameMem := c.frameMem
	r.regPool.releaseIn(c.regClass, c.regSize, c.registers)
	r.luaContPool.release(c)
	r.ReleaseMem(frameMem)
}

func (c *LuaCont) releaseUnwound(r *Runtime) {
	if c.Closure == nil {
		return
	}
	next := c.Next()
	for i := 1; i < len(c.registers); i++ {
		switch pending := c.registers[i].iface.(type) {
		case *LuaCont:
			if pending != c && pending != next {
				c.registers[i] = NilValue
				pending.releaseUnwound(r)
			}
		case *GoCont:
			if pending != next {
				c.registers[i] = NilValue
				pending.release(r)
			}
		}
	}
	c.release(r)
}

func (c *LuaCont) reconcileEtcMem(r *Runtime, skipReg code.Reg) {
	var liveMem uint64
	for idx, regVal := range c.registers {
		if code.Reg(idx) == skipReg {
			continue
		}
		if arr, ok := regVal.iface.([]Value); ok {
			liveMem += uint64(len(arr)) * uint64(unsafe.Sizeof(Value{}))
		}
	}
	if c.etcMem > liveMem {
		r.ReleaseMem(c.etcMem - liveMem)
		c.etcMem = liveMem
	}
}

// Push implements Cont.Push.
func (c *LuaCont) Push(r *Runtime, val Value) {
	opcode := c.code[c.pc]
	if opcode.HasType0() {
		r.RequireCPU(1)
		dst := opcode.GetA()
		if opcode.GetF() {
			// It's an etc
			r.RequireSize(unsafe.Sizeof(Value{}))
			c.acc = append(c.acc, val)
		} else {
			c.pc++
			setReg(c.registers, dst, val)
		}
	}
}

// PushEtc implements Cont.PushEtc.
func (c *LuaCont) PushEtc(r *Runtime, vals []Value) {
	for i, val := range vals {
		opcode := c.code[c.pc]
		if !opcode.HasType0() {
			return
		}
		if opcode.GetF() {
			rem := vals[i:]
			r.RequireCPU(uint64(len(rem)))
			r.RequireArrSize(unsafe.Sizeof(Value{}), len(rem))
			c.acc = append(c.acc, rem...)
			return
		}
		r.RequireCPU(1)
		c.pc++
		setReg(c.registers, opcode.GetA(), val)
	}
}

// Next implements Cont.Next.
func (c *LuaCont) Next() Cont {
	if len(c.registers) == 0 {
		return nil
	}
	next, ok := c.registers[0].TryCont()
	if !ok {
		return nil
	}
	return next
}

func (c *LuaCont) Parent() Cont {
	return c.Next()
}

//go:generate go run gen_runloop.go

// RunInThread implements Cont.RunInThread.
func (c *LuaCont) RunInThread(t *Thread) (Cont, error) {
	t.CheckCanceled()
	if t.areFlagsEnabled(HookFlagLine) {
		return c.runLoopInstrumented(t)
	}
	if t.resumable {
		if t.uncheckedBytecode && !c.fromBinary {
			return c.runLoopUncheckedResumable(t)
		}
		return c.runLoopResumable(t)
	}
	if t.uncheckedBytecode && !c.fromBinary {
		return c.runLoopUnchecked(t)
	}
	pc := c.pc
	consts := c.consts
	c.running = true
	opcodes := c.code
	regs := c.registers
	var steps uint64
RunLoop:
	for {
		steps++
		opcode := opcodeAt(opcodes, pc)
		if opcode.HasType1() {
			dst := opcode.GetA()
			x := getReg(regs, opcode.GetB())
			y := getReg(regs, opcode.GetC())
			var res Value
			var err error
			var ok bool
			switch opcode.GetX() {

			// Arithmetic

			case code.OpAdd:
				if ifaceType(x.iface) == int64IfaceType && ifaceType(y.iface) == int64IfaceType {
					res = Value{x.scalar + y.scalar, dummyInt64}
				} else if ifaceType(x.iface) == float64IfaceType && ifaceType(y.iface) == float64IfaceType {
					res = FloatValue(x.AsFloat() + y.AsFloat())
				} else if res, ok = Add(x, y); !ok {
					c.pc = pc
					t.RequireCPU(steps)
					steps = 0
					res, err = binaryArithFallback(t, metaAdd, x, y)
				}
			case code.OpSub:
				if ifaceType(x.iface) == int64IfaceType && ifaceType(y.iface) == int64IfaceType {
					res = Value{x.scalar - y.scalar, dummyInt64}
				} else if ifaceType(x.iface) == float64IfaceType && ifaceType(y.iface) == float64IfaceType {
					res = FloatValue(x.AsFloat() - y.AsFloat())
				} else if res, ok = Sub(x, y); !ok {
					c.pc = pc
					t.RequireCPU(steps)
					steps = 0
					res, err = binaryArithFallback(t, metaSub, x, y)
				}
			case code.OpMul:
				if ifaceType(x.iface) == int64IfaceType && ifaceType(y.iface) == int64IfaceType {
					res = Value{x.scalar * y.scalar, dummyInt64}
				} else if ifaceType(x.iface) == float64IfaceType && ifaceType(y.iface) == float64IfaceType {
					res = FloatValue(x.AsFloat() * y.AsFloat())
				} else if res, ok = Mul(x, y); !ok {
					c.pc = pc
					t.RequireCPU(steps)
					steps = 0
					res, err = binaryArithFallback(t, metaMul, x, y)
				}
			case code.OpDiv:
				if ifaceType(x.iface) == float64IfaceType && ifaceType(y.iface) == float64IfaceType {
					res = FloatValue(x.AsFloat() / y.AsFloat())
				} else if res, ok = Div(x, y); !ok {
					c.pc = pc
					t.RequireCPU(steps)
					steps = 0
					res, err = binaryArithFallback(t, metaDiv, x, y)
				}
			case code.OpFloorDiv:
				res, ok, err = Idiv(x, y)
				if !ok {
					c.pc = pc
					t.RequireCPU(steps)
					steps = 0
					res, err = binaryArithFallback(t, metaIdiv, x, y)
				}
			case code.OpMod:
				res, ok, err = Mod(x, y)
				if !ok {
					c.pc = pc
					t.RequireCPU(steps)
					steps = 0
					res, err = binaryArithFallback(t, metaMod, x, y)
				}
			case code.OpPow:
				res, ok = Pow(x, y)
				if !ok {
					c.pc = pc
					t.RequireCPU(steps)
					steps = 0
					res, err = binaryArithFallback(t, metaPow, x, y)
				}

			// Bitwise

			case code.OpBitAnd:
				c.pc = pc
				t.RequireCPU(steps)
				steps = 0
				res, err = band(t, x, y)
			case code.OpBitOr:
				c.pc = pc
				t.RequireCPU(steps)
				steps = 0
				res, err = bor(t, x, y)
			case code.OpBitXor:
				c.pc = pc
				t.RequireCPU(steps)
				steps = 0
				res, err = bxor(t, x, y)
			case code.OpShiftL:
				c.pc = pc
				t.RequireCPU(steps)
				steps = 0
				res, err = shl(t, x, y)
			case code.OpShiftR:
				c.pc = pc
				t.RequireCPU(steps)
				steps = 0
				res, err = shr(t, x, y)

			// Comparison

			case code.OpEq:
				var r bool
				c.pc = pc
				t.RequireCPU(steps)
				steps = 0
				r, err = eq(t, x, y)
				res = BoolValue(r)
			case code.OpLt:
				var r bool
				c.pc = pc
				t.RequireCPU(steps)
				steps = 0
				r, err = Lt(t, x, y)
				res = BoolValue(r)
			case code.OpLeq:
				var r bool
				c.pc = pc
				t.RequireCPU(steps)
				steps = 0
				r, err = le(t, x, y)
				res = BoolValue(r)

			// Concatenation

			case code.OpConcat:
				c.pc = pc
				t.RequireCPU(steps)
				steps = 0
				res, err = Concat(t, x, y)
			default:
				panic("unsupported")
			}
			if err != nil {
				c.pc = pc
				if steps > 0 {
					t.RequireCPU(steps)
				}
				t.CheckCanceled()
				return nil, err
			}
			setReg(regs, dst, res)
			pc++
			continue RunLoop
		}
		switch opcode.TypePfx() {
		case code.Type0Pfx:
			dst := opcode.GetA()
			if opcode.GetF() {
				// It's an etc: transfer ownership of c.acc into regs[dst].
				acc := c.acc
				c.acc = nil
				if prev, ok := getReg(regs, dst).iface.([]Value); ok {
					if len(prev) > 0 {
						prevMem := uint64(len(prev)) * uint64(unsafe.Sizeof(Value{}))
						t.ReleaseMem(prevMem)
						if c.etcMem >= prevMem {
							c.etcMem -= prevMem
						} else {
							c.etcMem = 0
						}
					}
				} else if c.etcMem > 0 {
					c.reconcileEtcMem(t.Runtime, dst)
				}
				c.etcMem += uint64(len(acc)) * uint64(unsafe.Sizeof(Value{}))
				setReg(regs, dst, ArrayValue(acc))
			} else {
				setReg(regs, dst, NilValue)
			}
			pc++
			continue RunLoop
		case code.Type2Pfx:
			reg := opcode.GetA()
			coll := getReg(regs, opcode.GetB())
			idx := getReg(regs, opcode.GetC())
			// Common case first: an integer key in the array part of a
			// table, with a non-nil value there.  Anything else goes the
			// general way.
			slot := arraySlot(coll, idx)
			if !opcode.GetF() {
				var val Value
				if slot != nil && !slot.IsNil() {
					steps++
					val = *slot
				} else {
					var err error
					c.pc = pc
					t.RequireCPU(steps)
					steps = 0
					val, err = Index(t, coll, idx)
					if err != nil {
						return nil, err
					}
				}
				setReg(regs, reg, val)
			} else {
				val := getReg(regs, reg)
				if slot != nil && !slot.IsNil() && !val.IsNil() && !coll.AsTable().frozen {
					steps++
					*slot = val
				} else {
					c.pc = pc
					t.RequireCPU(steps)
					steps = 0
					if err := SetIndex(t, coll, idx, val); err != nil {
						return nil, err
					}
				}
			}
			pc++
			continue RunLoop
		case code.Type8Pfx:
			c.pc = pc
			t.RequireCPU(steps)
			steps = 0
			reg := opcode.GetA()
			coll := getReg(regs, opcode.GetB())
			key := constAt(consts, uintptr(opcode.GetK8()))
			hint := hintAt(c.slotCache, pc)
			if !opcode.GetF() {
				val, err := indexStringAt(t, coll, key, hint)
				if err != nil {
					return nil, err
				}
				setReg(regs, reg, val)
			} else if err := setIndexStringAt(t, coll, key, getReg(regs, reg), hint); err != nil {
				return nil, err
			}
			pc++
			continue RunLoop
		case code.Type3Pfx:
			n := opcode.GetN()
			var val Value
			switch opcode.GetY() {
			case code.OpInt16:
				val = IntValue(int64(int16(n)))
			case code.OpStr2:
				val = Value{scalar: uint64(2)<<56 | uint64(uint16(n)), iface: dummyShortString}
			case code.OpK:
				val = constAt(consts, uintptr(n))
			case code.OpClosureK:
				c.pc = pc
				t.RequireCPU(steps)
				steps = 0
				val = FunctionValue(NewClosure(t.Runtime, constAt(consts, uintptr(n)).AsCode()))
			default:
				panic("Unsupported opcode")
			}
			dst := opcode.GetA()
			if opcode.GetF() {
				c.pc = pc
				if steps > 0 {
					t.RequireCPU(steps)
					steps = 0
				}
				// dst must contain a continuation
				cont := getReg(regs, dst).AsCont()
				cont.Push(t.Runtime, val)
			} else {
				setReg(regs, dst, val)
			}
			pc++
			continue RunLoop
		case code.Type4Pfx:
			dst := opcode.GetA()
			var res Value
			var ok bool
			var err error
			if opcode.HasType4a() {
				val := getReg(regs, opcode.GetB())
				switch opcode.GetUnOp() {
				case code.OpNeg:
					res, ok = Unm(val)
					if !ok {
						c.pc = pc
						t.RequireCPU(steps)
						steps = 0
						res, err = unaryArithFallback(t, metaUnm, val)
					}
				case code.OpBitNot:
					c.pc = pc
					t.RequireCPU(steps)
					steps = 0
					res, err = bnot(t, val)
				case code.OpLen:
					c.pc = pc
					t.RequireCPU(steps)
					steps = 0
					res, err = Len(t, val)
				case code.OpCont, code.OpTailCont:
					// Continue, inlined by hand: the compiler won't, as
					// each call it can't inline costs most of its budget
					// (57 of 80), and this makes three.
					c.pc = pc
					t.RequireCPU(steps)
					steps = 0
					var next Cont = c
					if opcode.GetUnOp() == code.OpTailCont {
						next = c.Next()
					}
					switch f := val.iface.(type) {
					case *Closure:
						res = ContValue(NewLuaCont(t, f, next))
					case *GoFunction:
						res = ContValue(NewGoCont(t, f, next))
					default:
						var cont Cont
						cont, err = continueCall(t, val, next)
						res = ContValue(cont)
					}
				case code.OpId:
					res = val
				case code.OpLoad:
					// rB holds a box: its contents (ir.LowerCells).
					if box, isBox := val.iface.(Cell); isBox {
						res = box.get()
					} else {
						err = errNotABox
					}
				case code.OpStore:
					// rA holds a box: val goes into it.
					if box, isBox := getReg(regs, dst).iface.(Cell); isBox {
						box.set(val)
						pc++
						continue RunLoop
					}
					err = errNotABox
				case code.OpUpvalue:
					// rB holds a box: the closure rA captures it.
					if box, isBox := val.iface.(Cell); isBox {
						clos := getReg(regs, dst).AsClosure()
						if clos.upvalueIndex >= len(clos.Upvalues) {
							err = errTooManyUpvalues
							break
						}
						clos.AddUpvalue(box)
						pc++
						continue RunLoop
					}
					err = errNotABox
				case code.OpEtcId:
					c.pc = pc
					t.RequireCPU(steps)
					steps = 0
					cont := getReg(regs, dst).AsCont()
					var etc []Value
					var etcMem uint64
					etc, etcMem, err = expandVarargs(t, val)
					if err != nil {
						break
					}
					cont.PushEtc(t.Runtime, etc)
					if etcMem > 0 {
						t.ReleaseMem(etcMem)
					}
					pc++
					continue RunLoop
				case code.OpTruth:
					res = BoolValue(Truth(val))
				case code.OpNot:
					res = BoolValue(!Truth(val))
				case code.OpMkVarargTable:
					c.pc = pc
					t.RequireCPU(steps)
					steps = 0
					arr := val.AsArray()
					if arrMem := uint64(len(arr)) * uint64(unsafe.Sizeof(Value{})); arrMem > 0 {
						// Backing slice ownership moves from the frame to the vararg table.
						if c.etcMem >= arrMem {
							c.etcMem -= arrMem
						} else {
							c.etcMem = 0
						}
					}
					tbl := TableValue(t.newVarargTable(arr))
					// Overwrite the etc register so ... expansion reads from
					// the table (respecting t.n modifications).
					setReg(regs, opcode.GetB(), tbl)
					res = tbl
				case code.OpCheckNotDefined:
					// Lua 5.5: check that _ENV[name] is not already defined.
					// Used by "global x = value" declarations.  _ENV is
					// indexed as any value is, so it needn't be a table.
					c.pc = pc
					t.RequireCPU(steps)
					steps = 0
					env := getReg(regs, dst) // rA = _ENV
					// val is rB = index (name)
					v, err := Index(t, env, val)
					if err == nil && !v.IsNil() {
						err = fmt.Errorf("global '%s' already defined", val.AsString())
					}
					if err != nil {
						return nil, err
					}
					pc++
					continue RunLoop
				default:
					panic("unsupported")
				}
			} else {
				// Type 4b
				switch code.UnOpK(opcode.GetUnOp()) {
				case code.OpCC:
					res = ContValue(c)
				case code.OpTable:
					c.pc = pc
					t.RequireCPU(steps)
					steps = 0
					res = TableValue(t.NewTableWithCapacity(opcode.GetL().TableCapacity()))
				case code.OpStr0:
					res = emptyStringValue
				case code.OpStr1:
					res = singleByteStringValues[opcode.GetL()]
				case code.OpBool:
					res = BoolValue(opcode.GetL().ToBool())
				case code.OpNil:
					res = NilValue
				case code.OpNewBox:
					c.pc = pc
					t.RequireCPU(steps)
					steps = 0
					t.RequireSize(unsafe.Sizeof(cellBox{}))
					res = BoxValue(newCellWithID(t.nextID(), NilValue))
				default:
					panic("unsupported")
				}
			}
			if err != nil {
				c.pc = pc
				if steps > 0 {
					t.RequireCPU(steps)
				}
				t.CheckCanceled()
				return nil, err
			}
			if opcode.GetF() {
				c.pc = pc
				if steps > 0 {
					t.RequireCPU(steps)
					steps = 0
				}
				getReg(regs, dst).AsCont().Push(t.Runtime, res)
			} else {
				setReg(regs, dst, res)
			}
			pc++
			continue RunLoop
		case code.Type5Pfx:
			switch opcode.GetJ() {
			case code.OpJump:
				offset := int32(opcode.GetOffset())
				c.pc = pc
				t.RequireCPU(steps)
				steps = 0
				if offset <= 0 {
					t.CheckCanceled()
				}
				pc += offset
				continue RunLoop
			case code.OpJumpIf:
				c.pc = pc
				t.RequireCPU(steps)
				steps = 0
				test := Truth(getReg(regs, opcode.GetA()))
				if test == opcode.GetF() {
					offset := int32(opcode.GetOffset())
					if offset <= 0 {
						t.CheckCanceled()
					}
					pc += offset
				} else {
					pc++
				}
				continue RunLoop
			case code.OpCall:
				c.pc = pc
				contReg := opcode.GetA()
				isTail := opcode.GetF() // Can mean tail call or simple return

				// The register holds either a continuation or the callee,
				// whose frame the call makes: Continue inlined by hand, as
				// for the cont opcodes.  r0 always holds the caller's
				// continuation, so "call r0", a return, needs no test; a
				// continuation anywhere else was made by a cont opcode.  A
				// callee stays in its register, which the call leaves alone:
				// it may be a local.
				callee := getReg(regs, contReg)
				var next Cont
				isCont := true
				if contReg == code.ValueReg(0) {
					next = callee.AsCont()
				} else if lc, ok := callee.iface.(*LuaCont); ok {
					next = lc
				} else {
					isCont = false
					var cnext Cont = c
					if isTail {
						cnext = c.Next()
					}
					switch f := callee.iface.(type) {
					case *Closure:
						next = NewLuaCont(t, f, cnext)
					case *GoFunction:
						next = NewGoCont(t, f, cnext)
					default:
						if next, isCont = callee.TryCont(); !isCont {
							t.RequireCPU(steps)
							steps = 0
							var err error
							if next, err = continueCall(t, callee, cnext); err != nil {
								c.pc = pc
								return nil, err
							}
						}
					}
				}
				pc++

				// Push the arguments listed in the operand words, then skip
				// the words.  The receiver is usually a Lua function's
				// frame: a value its receive opcode puts in a register is
				// stored there directly, which is Push inlined by hand (the
				// compiler can't, as Push has to call out for varargs).
				if n := opcode.GetArgCount(); n > 0 {
					lnext, isLua := next.(*LuaCont)
					var gnext *GoCont
					if !isLua {
						gnext, _ = next.(*GoCont)
					}
					for ; n > 0; pc++ {
						w := opcodeAt(opcodes, pc)
						clear := w.ArgClears()
						for k, reg := range [3]code.Reg{w.GetA(), w.GetB(), w.GetC()} {
							if n == 0 {
								break
							}
							arg := getReg(regs, reg)
							if isLua {
								if r := lnext.code[lnext.pc]; r.HasType0() && !r.GetF() {
									steps++
									lnext.pc++
									setReg(lnext.registers, r.GetA(), arg)
								} else {
									if steps > 0 {
										t.RequireCPU(steps)
										steps = 0
									}
									lnext.Push(t.Runtime, arg)
								}
							} else if gnext != nil && gnext.nArgs < len(gnext.args) {
								gnext.args[gnext.nArgs] = arg
								gnext.nArgs++
							} else {
								if steps > 0 {
									t.RequireCPU(steps)
									steps = 0
								}
								next.Push(t.Runtime, arg)
							}
							if clear[k] {
								setReg(regs, reg, NilValue)
							}
							n--
						}
					}
				}
				if steps > 0 {
					t.RequireCPU(steps)
				}
				t.CheckCanceled()
				c.pc = pc
				if len(c.acc) > 0 {
					t.ReleaseArrSize(unsafe.Sizeof(Value{}), len(c.acc))
					c.acc = nil
				}
				c.running = false

				if isTail && t.size() > c.closeStackBase {
					// Leaving this continuation for good: close what it has
					// left to close, before debug hooks are called.  There is
					// seldom anything, hence the test before the call.
					if err := t.cleanupCloseStack(c, c.closeStackBase, nil); err != nil {
						if !isCont {
							releaseCont(t.Runtime, next)
						}
						return nil, err
					}
				}

				// We clear the register containing the continuation to allow
				// garbage collection, once nothing can fail that needs to
				// know where this returns (an error in closing, above).
				if isCont {
					c.clearReg(contReg)
				}

				if t.areFlagsEnabled(HookFlagCall | HookFlagReturn) {
					switch {
					case contReg == code.ValueReg(0):
						_ = t.triggerReturn(t, c)
					case isTail:
						_ = t.triggerTailCall(t, next)
					default:
						_ = t.triggerCall(t, next)
					}
				}

				if isTail {
					// It's a tail call.  There is no error, so nothing will
					// reference c anymore, therefore we are safe to give it to
					// the pool for reuse.  It must be done after debug hooks
					// are called because they may use c.
					c.release(t.Runtime)
				}
				return next, nil
			case code.OpClStack:
				c.pc = pc
				t.RequireCPU(steps)
				steps = 0
				if opcode.GetF() {
					// Push to close stack, if the value can be closed and
					// the thread can have one to close
					v := getReg(regs, opcode.GetA())
					if err := t.pushToBeClosed(v); err != nil {
						return nil, err
					}
				} else {
					// Truncate close stack
					h := c.closeStackBase + int(opcode.GetClStackOffset())
					if err := t.cleanupCloseStack(c, h, nil); err != nil {
						return nil, err
					}
				}
				pc++
				continue RunLoop
			default:
				panic("unsupported")
			}
		case code.Type6Pfx:
			c.pc = pc
			t.RequireCPU(steps)
			steps = 0
			dst := opcode.GetA()
			etc, etcMem, etcErr := expandVarargs(t, getReg(regs, opcode.GetB()))
			if etcErr != nil {
				return nil, etcErr
			}
			idx := int(opcode.GetM())
			if opcode.GetF() {
				tbl := getReg(regs, dst).AsTable()
				for i, v := range etc {
					t.SetTable(tbl, IntValue(int64(i+idx)), v)
				}
			} else {
				var val Value
				if idx < len(etc) {
					val = etc[idx]
				}
				setReg(regs, dst, val)
			}
			if etcMem > 0 {
				t.ReleaseMem(etcMem)
			}
			pc++
			continue RunLoop
		case code.Type7Pfx:
			// An opcode that decides the jump following it, which it takes
			// itself or steps over (code/doc.go, Type 7).
			switch opcode.GetP() {
			case code.OpAdvFor:
				startReg, stopReg, stepReg := opcode.GetA(), opcode.GetB(), opcode.GetC()
				start := getReg(regs, startReg)
				stop := getReg(regs, stopReg)
				step := getReg(regs, stepReg)
				// Advance for loop.  All registers are assumed to contain
				// numeric values because they have been prepared previously.
				// The loop is done if the next value has passed the limit, or
				// if the start has passed the next value, which means the
				// addition wrapped around.
				var (
					next Value
					done bool
				)
				if ifaceType(start.iface) == int64IfaceType && ifaceType(step.iface) == int64IfaceType {
					// An integer loop: preparation made the limit an integer
					// too, so this is all integer arithmetic.
					s, st, lim := start.AsInt(), step.AsInt(), stop.AsInt()
					n := s + st
					done = forPassedInt(n, lim, st) || forPassedInt(s, n, st)
					next = IntValue(n)
				} else {
					next, _ = Add(start, step)
					done = forPassed(next, stop, step) || forPassed(start, next, step)
				}
				if !done {
					setReg(regs, startReg, next)
				}
				c.pc = pc
				t.RequireCPU(steps)
				steps = 0
				t.CheckCanceled()
				pc = jumpAfter(opcodes, pc, !done)
				continue RunLoop
			case code.OpPrepFor:
				c.pc = pc
				t.RequireCPU(steps)
				steps = 0
				t.CheckCanceled()
				startReg, stopReg, stepReg := opcode.GetA(), opcode.GetB(), opcode.GetC()
				rawStart, rawStep := getReg(regs, startReg), getReg(regs, stepReg)
				start, tstart := toNumberValueMetered(t.Runtime, rawStart)
				stop, tstop := toNumberValueMetered(t.Runtime, getReg(regs, stopReg))
				step, tstep := toNumberValueMetered(t.Runtime, rawStep)
				if tstart == NaN || tstop == NaN || tstep == NaN {
					c.pc = pc
					var (
						role string
						val  Value
					)
					switch {
					case tstart == NaN:
						role, val = "initial value", start
					case tstop == NaN:
						role, val = "limit", stop
					default:
						role, val = "step", step
					}
					return nil, fmt.Errorf("'for' %s: expected number, got %s", role, val.CustomTypeName())
				}
				if tstart == IsInt && rawStart.NumberType() != IntType {
					start, tstart = FloatValue(float64(start.AsInt())), IsFloat
				}
				if tstep == IsInt && rawStep.NumberType() != IntType {
					step, tstep = FloatValue(float64(step.AsInt())), IsFloat
				}
				// The loop is done with integers if start and step are
				// both integers, whatever the limit.
				intLoop := tstart == IsInt && tstep == IsInt
				// Make sure start and step have the same numeric type
				if tstart != tstep {
					// One is a float, one is an int, turn them both to floats
					if tstart == IsInt {
						start = FloatValue(float64(start.AsInt()))
					} else {
						step = FloatValue(float64(step.AsInt()))
					}
				}
				// A 0 step is an error
				if isZero(step) {
					c.pc = pc
					return nil, errors.New("'for' step is zero")
				}
				// The loop may have no iteration at all.
				var done bool
				if intLoop {
					// Make the limit an integer too, so that advancing the
					// loop only deals with integers.
					var ok bool
					stop, ok = forLimit(stop, tstop, step.AsInt())
					done = !ok || forPassedInt(start.AsInt(), stop.AsInt(), step.AsInt())
				} else {
					done = forPassed(start, stop, step)
				}
				setReg(regs, startReg, start)
				setReg(regs, stopReg, stop)
				setReg(regs, stepReg, step)
				pc = jumpAfter(opcodes, pc, done)
				continue RunLoop

			// The predicates: the comparison decides the jump.

			case code.OpIfEq:
				c.pc = pc
				t.RequireCPU(steps)
				steps = 0
				x := getReg(regs, opcode.GetB())
				y := getReg(regs, opcode.GetC())
				var r bool
				if ifaceType(x.iface) == int64IfaceType && ifaceType(y.iface) == int64IfaceType {
					r = x.scalar == y.scalar
				} else if ifaceType(x.iface) == float64IfaceType && ifaceType(y.iface) == float64IfaceType {
					r = x.AsFloat() == y.AsFloat()
				} else {
					t.CheckCanceled()
					var err error
					r, err = eq(t, x, y)
					if err != nil {
						return nil, err
					}
				}
				nextPC := jumpAfter(opcodes, pc, r != opcode.Negated())
				if nextPC <= pc {
					t.CheckCanceled()
				}
				pc = nextPC
				continue RunLoop
			case code.OpIfLt:
				c.pc = pc
				t.RequireCPU(steps)
				steps = 0
				x := getReg(regs, opcode.GetB())
				y := getReg(regs, opcode.GetC())
				var r bool
				if ifaceType(x.iface) == int64IfaceType && ifaceType(y.iface) == int64IfaceType {
					r = x.AsInt() < y.AsInt()
				} else if ifaceType(x.iface) == float64IfaceType && ifaceType(y.iface) == float64IfaceType {
					r = x.AsFloat() < y.AsFloat()
				} else {
					t.CheckCanceled()
					var err error
					r, err = Lt(t, x, y)
					if err != nil {
						return nil, err
					}
				}
				nextPC := jumpAfter(opcodes, pc, r != opcode.Negated())
				if nextPC <= pc {
					t.CheckCanceled()
				}
				pc = nextPC
				continue RunLoop
			case code.OpIfLeq:
				c.pc = pc
				t.RequireCPU(steps)
				steps = 0
				x := getReg(regs, opcode.GetB())
				y := getReg(regs, opcode.GetC())
				var r bool
				if ifaceType(x.iface) == int64IfaceType && ifaceType(y.iface) == int64IfaceType {
					r = x.AsInt() <= y.AsInt()
				} else if ifaceType(x.iface) == float64IfaceType && ifaceType(y.iface) == float64IfaceType {
					r = x.AsFloat() <= y.AsFloat()
				} else {
					t.CheckCanceled()
					var err error
					r, err = le(t, x, y)
					if err != nil {
						return nil, err
					}
				}
				nextPC := jumpAfter(opcodes, pc, r != opcode.Negated())
				if nextPC <= pc {
					t.CheckCanceled()
				}
				pc = nextPC
				continue RunLoop
			default:
				panic("unsupported")
			}
		}
	}
	// return nil, errors.New("Invalid PC")
}

// jumpAfter returns where execution goes after the opcode at pc and the
// jump that follows it: the jump's target if it is taken, else the opcode
// after the jump.
func jumpAfter(opcodes []code.Opcode, pc int32, taken bool) int32 {
	pc++
	if taken {
		return pc + int32(opcodeAt(opcodes, pc).GetOffset())
	}
	return pc + 1
}

// forPassed returns whether v has passed the limit of a for loop with the
// given step: it is beyond the limit in the direction of the step, or any
// operand is NaN. The values must be numbers.
func forPassed(v, limit, step Value) bool {
	if isPositive(step) {
		return !numIsLessOrEqual(v, limit)
	}
	if isNegative(step) {
		return !numIsLessOrEqual(limit, v)
	}
	return true
}

// forPassedInt is forPassed for an integer loop.
func forPassedInt(v, limit, step int64) bool {
	if step > 0 {
		return v > limit
	}
	return v < limit
}

// forLimit returns the limit of an integer for loop as an integer.  The loop
// runs while its variable has not passed the limit, which may be a float, and
// stops rather than wrap around, so a float limit can be replaced by the
// nearest integer on the loop's side of it: rounded down for a positive step,
// up for a negative one.  A limit beyond the integer range in the direction
// of the loop is replaced by the end of the range, as the loop stops at
// overflow anyway; one beyond the range in the other direction can never be
// reached, so ok is false and the loop does not run.  NaN never runs.
func forLimit(limit Value, tlimit NumberType, step int64) (Value, bool) {
	if tlimit == IsInt {
		return limit, true
	}
	f := limit.AsFloat()
	if math.IsNaN(f) {
		return limit, false
	}
	if step > 0 {
		f = math.Floor(f)
	} else {
		f = math.Ceil(f)
	}
	if f >= -1<<63 && f < 1<<63 {
		return IntValue(int64(f)), true
	}
	if f > 0 {
		if step < 0 {
			return limit, false
		}
		return IntValue(math.MaxInt64), true
	}
	if step > 0 {
		return limit, false
	}
	return IntValue(math.MinInt64), true
}

// DebugInfo implements Cont.DebugInfo.
func (c *LuaCont) DebugInfo() *DebugInfo {
	pc := c.pc
	if !c.running {
		pc--
	}
	var currentLine int32 = -1
	if pc >= 0 && int(pc) < len(c.lines) {
		currentLine = c.lines[pc]
	}
	name := c.name
	if name == "" {
		name = "<lua function>"
	}
	return &DebugInfo{
		Source:      c.source,
		Name:        name,
		CurrentLine: currentLine,
	}
}

func (c *LuaCont) clearReg(reg code.Reg) {
	c.registers[reg] = NilValue
}

func toNumberValueMetered(r *Runtime, v Value) (Value, NumberType) {
	if slen, ok := v.stringLen(); ok && slen > 64 {
		r.RequireCPU(uint64(slen / 64))
	}
	return ToNumberValue(v)
}
