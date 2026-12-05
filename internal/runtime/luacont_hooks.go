package runtime

import (
	"errors"
	"fmt"
	"unsafe"

	"github.com/cafecito-games/luascript/internal/code"
)

// runLoopInstrumented executes the continuation with per-instruction line hook
// and resumable suspension checks enabled. It is selected once per RunInThread
// call when resumable execution or HookFlagLine is active so the default run
// loop avoids hook checks, suspension checks, and line table loads.
func (c *LuaCont) runLoopInstrumented(t *Thread) (Cont, error) {
	pc := c.pc
	consts := c.consts
	lines := c.lines
	var lastLine int32
	c.running = true
	opcodes := c.code
	regs := c.registers
RunLoop:
	for {
		if t.ShouldSuspend() && t.CanSuspend() {
			c.pc = pc
			c.running = false
			return c, ErrBudgetSuspended
		}
		c.pc = pc
		if t.areFlagsEnabled(HookFlagLine) && int(pc) < len(lines) {
			line := lines[pc]
			if line > 0 && line != lastLine {
				lastLine = line
				if err := t.triggerLine(t, c, line); err != nil {
					return nil, err
				}
			}
		}
		t.RequireCPU(1)
		t.CheckCanceled()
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
					res, err = binaryArithFallback(t, metaAdd, x, y)
				}
			case code.OpSub:
				if ifaceType(x.iface) == int64IfaceType && ifaceType(y.iface) == int64IfaceType {
					res = Value{x.scalar - y.scalar, dummyInt64}
				} else if ifaceType(x.iface) == float64IfaceType && ifaceType(y.iface) == float64IfaceType {
					res = FloatValue(x.AsFloat() - y.AsFloat())
				} else if res, ok = Sub(x, y); !ok {
					c.pc = pc
					res, err = binaryArithFallback(t, metaSub, x, y)
				}
			case code.OpMul:
				if ifaceType(x.iface) == int64IfaceType && ifaceType(y.iface) == int64IfaceType {
					res = Value{x.scalar * y.scalar, dummyInt64}
				} else if ifaceType(x.iface) == float64IfaceType && ifaceType(y.iface) == float64IfaceType {
					res = FloatValue(x.AsFloat() * y.AsFloat())
				} else if res, ok = Mul(x, y); !ok {
					c.pc = pc
					res, err = binaryArithFallback(t, metaMul, x, y)
				}
			case code.OpDiv:
				if ifaceType(x.iface) == float64IfaceType && ifaceType(y.iface) == float64IfaceType {
					res = FloatValue(x.AsFloat() / y.AsFloat())
				} else if res, ok = Div(x, y); !ok {
					c.pc = pc
					res, err = binaryArithFallback(t, metaDiv, x, y)
				}
			case code.OpFloorDiv:
				res, ok, err = Idiv(x, y)
				if !ok {
					c.pc = pc
					res, err = binaryArithFallback(t, metaIdiv, x, y)
				}
			case code.OpMod:
				res, ok, err = Mod(x, y)
				if !ok {
					c.pc = pc
					res, err = binaryArithFallback(t, metaMod, x, y)
				}
			case code.OpPow:
				res, ok = Pow(x, y)
				if !ok {
					c.pc = pc
					res, err = binaryArithFallback(t, metaPow, x, y)
				}

			// Bitwise

			case code.OpBitAnd:
				c.pc = pc
				res, err = band(t, x, y)
			case code.OpBitOr:
				c.pc = pc
				res, err = bor(t, x, y)
			case code.OpBitXor:
				c.pc = pc
				res, err = bxor(t, x, y)
			case code.OpShiftL:
				c.pc = pc
				res, err = shl(t, x, y)
			case code.OpShiftR:
				c.pc = pc
				res, err = shr(t, x, y)

			// Comparison

			case code.OpEq:
				var r bool
				c.pc = pc
				r, err = eq(t, x, y)
				res = BoolValue(r)
			case code.OpLt:
				var r bool
				c.pc = pc
				r, err = Lt(t, x, y)
				res = BoolValue(r)
			case code.OpLeq:
				var r bool
				c.pc = pc
				r, err = le(t, x, y)
				res = BoolValue(r)

			// Concatenation

			case code.OpConcat:
				c.pc = pc
				res, err = Concat(t, x, y)
			default:
				panic("unsupported")
			}
			if err != nil {
				c.pc = pc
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
				if prev, ok := regs[dst].iface.([]Value); ok {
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
			slot := arraySlot(coll, idx)
			if !opcode.GetF() {
				var val Value
				if slot != nil && !slot.IsNil() {
					t.RequireCPU(1)
					val = *slot
				} else {
					var err error
					c.pc = pc
					val, err = Index(t, coll, idx)
					if err != nil {
						return nil, err
					}
				}
				setReg(regs, reg, val)
			} else {
				val := getReg(regs, reg)
				if slot != nil && !slot.IsNil() && !val.IsNil() && !coll.AsTable().frozen {
					t.RequireCPU(1)
					*slot = val
				} else {
					c.pc = pc
					if err := SetIndex(t, coll, idx, val); err != nil {
						return nil, err
					}
				}
			}
			pc++
			continue RunLoop
		case code.Type8Pfx:
			reg := opcode.GetA()
			coll := getReg(regs, opcode.GetB())
			key := constAt(consts, uintptr(opcode.GetK8()))
			hint := hintAt(c.slotCache, pc)
			c.pc = pc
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
				val = FunctionValue(NewClosure(t.Runtime, constAt(consts, uintptr(n)).AsCode()))
			default:
				panic("Unsupported opcode")
			}
			dst := opcode.GetA()
			if opcode.GetF() {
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
						res, err = unaryArithFallback(t, metaUnm, val)
					}
				case code.OpBitNot:
					c.pc = pc
					res, err = bnot(t, val)
				case code.OpLen:
					c.pc = pc
					res, err = Len(t, val)
				case code.OpCont, code.OpTailCont:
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
					if box, isBox := val.iface.(Cell); isBox {
						res = box.get()
					} else {
						err = errNotABox
					}
				case code.OpStore:
					if box, isBox := regs[dst].iface.(Cell); isBox {
						box.set(val)
						pc++
						continue RunLoop
					}
					err = errNotABox
				case code.OpUpvalue:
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
					arr := val.AsArray()
					if arrMem := uint64(len(arr)) * uint64(unsafe.Sizeof(Value{})); arrMem > 0 {
						if c.etcMem >= arrMem {
							c.etcMem -= arrMem
						} else {
							c.etcMem = 0
						}
					}
					tbl := TableValue(t.newVarargTable(arr))
					setReg(regs, opcode.GetB(), tbl)
					res = tbl
				case code.OpCheckNotDefined:
					env := getReg(regs, dst)
					c.pc = pc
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
				switch code.UnOpK(opcode.GetUnOp()) {
				case code.OpCC:
					res = ContValue(c)
				case code.OpTable:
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
					t.RequireSize(unsafe.Sizeof(cellBox{}))
					res = BoxValue(newCellWithID(t.nextID(), NilValue))
				default:
					panic("unsupported")
				}
			}
			if err != nil {
				c.pc = pc
				return nil, err
			}
			if opcode.GetF() {
				getReg(regs, dst).AsCont().Push(t.Runtime, res)
			} else {
				setReg(regs, dst, res)
			}
			pc++
			continue RunLoop
		case code.Type5Pfx:
			switch opcode.GetJ() {
			case code.OpJump:
				pc += int32(opcode.GetOffset())
				continue RunLoop
			case code.OpJumpIf:
				test := Truth(getReg(regs, opcode.GetA()))
				if test == opcode.GetF() {
					pc += int32(opcode.GetOffset())
				} else {
					pc++
				}
				continue RunLoop
			case code.OpCall:
				contReg := opcode.GetA()
				isTail := opcode.GetF()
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
							var err error
							if next, err = continueCall(t, callee, cnext); err != nil {
								c.pc = pc
								return nil, err
							}
						}
					}
				}
				pc++

				if n := opcode.GetArgCount(); n > 0 {
					lnext, isLua := next.(*LuaCont)
					for ; n > 0; pc++ {
						w := opcodeAt(opcodes, pc)
						clear := w.ArgClears()
						for k, reg := range [3]code.Reg{w.GetA(), w.GetB(), w.GetC()} {
							if n == 0 {
								break
							}
							arg := getReg(regs, reg)
							if !isLua {
								next.Push(t.Runtime, arg)
							} else if r := lnext.code[lnext.pc]; r.HasType0() && !r.GetF() {
								t.RequireCPU(1)
								lnext.pc++
								setReg(lnext.registers, r.GetA(), arg)
							} else {
								lnext.Push(t.Runtime, arg)
							}
							if clear[k] {
								setReg(regs, reg, NilValue)
							}
							n--
						}
					}
				}
				c.pc = pc
				if len(c.acc) > 0 {
					t.ReleaseArrSize(unsafe.Sizeof(Value{}), len(c.acc))
					c.acc = nil
				}
				c.running = false

				if isTail && t.size() > c.closeStackBase {
					if err := t.cleanupCloseStack(c, c.closeStackBase, nil); err != nil {
						if !isCont {
							releaseCont(t.Runtime, next)
						}
						return nil, err
					}
				}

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
					c.release(t.Runtime)
				}
				return next, nil
			case code.OpClStack:
				if opcode.GetF() {
					v := getReg(regs, opcode.GetA())
					if err := t.pushToBeClosed(v); err != nil {
						c.pc = pc
						return nil, err
					}
				} else {
					h := c.closeStackBase + int(opcode.GetClStackOffset())
					c.pc = pc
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
			dst := opcode.GetA()
			etc, etcMem, etcErr := expandVarargs(t, getReg(regs, opcode.GetB()))
			if etcErr != nil {
				c.pc = pc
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
			switch opcode.GetP() {
			case code.OpAdvFor:
				startReg, stopReg, stepReg := opcode.GetA(), opcode.GetB(), opcode.GetC()
				start := getReg(regs, startReg)
				stop := getReg(regs, stopReg)
				step := getReg(regs, stepReg)
				var (
					next Value
					done bool
				)
				if ifaceType(start.iface) == int64IfaceType && ifaceType(step.iface) == int64IfaceType {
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
				pc = jumpAfter(opcodes, pc, !done)
				continue RunLoop
			case code.OpPrepFor:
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
				intLoop := tstart == IsInt && tstep == IsInt
				if tstart != tstep {
					if tstart == IsInt {
						start = FloatValue(float64(start.AsInt()))
					} else {
						step = FloatValue(float64(step.AsInt()))
					}
				}
				if isZero(step) {
					c.pc = pc
					return nil, errors.New("'for' step is zero")
				}
				var done bool
				if intLoop {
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
			case code.OpIfEq:
				x := getReg(regs, opcode.GetB())
				y := getReg(regs, opcode.GetC())
				var r bool
				if ifaceType(x.iface) == int64IfaceType && ifaceType(y.iface) == int64IfaceType {
					r = x.scalar == y.scalar
				} else if ifaceType(x.iface) == float64IfaceType && ifaceType(y.iface) == float64IfaceType {
					r = x.AsFloat() == y.AsFloat()
				} else {
					var err error
					c.pc = pc
					r, err = eq(t, x, y)
					if err != nil {
						return nil, err
					}
				}
				pc = jumpAfter(opcodes, pc, r != opcode.Negated())
				continue RunLoop
			case code.OpIfLt:
				x := getReg(regs, opcode.GetB())
				y := getReg(regs, opcode.GetC())
				var r bool
				if ifaceType(x.iface) == int64IfaceType && ifaceType(y.iface) == int64IfaceType {
					r = x.AsInt() < y.AsInt()
				} else if ifaceType(x.iface) == float64IfaceType && ifaceType(y.iface) == float64IfaceType {
					r = x.AsFloat() < y.AsFloat()
				} else {
					var err error
					c.pc = pc
					r, err = Lt(t, x, y)
					if err != nil {
						return nil, err
					}
				}
				pc = jumpAfter(opcodes, pc, r != opcode.Negated())
				continue RunLoop
			case code.OpIfLeq:
				x := getReg(regs, opcode.GetB())
				y := getReg(regs, opcode.GetC())
				var r bool
				if ifaceType(x.iface) == int64IfaceType && ifaceType(y.iface) == int64IfaceType {
					r = x.AsInt() <= y.AsInt()
				} else if ifaceType(x.iface) == float64IfaceType && ifaceType(y.iface) == float64IfaceType {
					r = x.AsFloat() <= y.AsFloat()
				} else {
					var err error
					c.pc = pc
					r, err = le(t, x, y)
					if err != nil {
						return nil, err
					}
				}
				pc = jumpAfter(opcodes, pc, r != opcode.Negated())
				continue RunLoop
			default:
				panic("unsupported")
			}
		}
	}
}
