package runtime

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"

	"github.com/cafecito-games/luascript/internal/ast"
	"github.com/cafecito-games/luascript/internal/astcomp"
	"github.com/cafecito-games/luascript/internal/code"
	"github.com/cafecito-games/luascript/internal/ircomp"
	"github.com/cafecito-games/luascript/internal/parsing"
	"github.com/cafecito-games/luascript/internal/scanner"
)

// RawGet returns the item in a table for the given key, or nil if t is nil.  It
// doesn't check the metatable of t.
func RawGet(t *Table, k Value) Value {
	if t == nil {
		return NilValue
	}
	return t.Get(k)
}

const maxIndexChainLength = 2000
const maxCallChainLength = 15 // Lua 5.5: limit __call metamethod chain

// Index returns the item in a collection for the given key k, using the
// '__index' metamethod if appropriate.
// Index always consumes CPU.
func Index(t *Thread, coll Value, k Value) (Value, error) {
	t.RequireCPU(1)
	kind := keyKindOf(k)
	tbl, ok := coll.TryTable()
	if ok {
		var val Value
		if kind == stringKey {
			val = tbl.getStringWithRuntime(t.Runtime, k)
		} else {
			val = tbl.getWithRuntime(t.Runtime, k)
		}
		if !val.IsNil() {
			return val, nil
		}
	}
	return indexChain(t, coll, k, tbl, kind)
}

// keyKindOf says whether k is a string, which lets a lookup compare keys
// without a call.  The test is one compare of the type word.
func keyKindOf(k Value) keyKind {
	if _, ok := k.iface.(string); ok {
		return stringKey
	}
	return anyKey
}

// IndexString is Index for a key known to be a string, as in field access.
// The table lookup then skips the array part and compares keys without a
// call.
func IndexString(t *Thread, coll Value, k Value) (Value, error) {
	t.RequireCPU(1)
	tbl, ok := coll.TryTable()
	if ok {
		if val := tbl.getStringWithRuntime(t.Runtime, k); !val.IsNil() {
			return val, nil
		}
	}
	return indexChain(t, coll, k, tbl, stringKey)
}

// indexChain is the uncommon part of Index: coll[k] was not found in coll
// itself (tbl is coll as a table, or nil if coll is not one), so the
// '__index' metamethod decides.  A table metamethod is looked up in turn, a
// function one is called.
func indexChain(t *Thread, coll Value, k Value, tbl *Table, kind keyKind) (Value, error) {
	return indexChainFrom(t, coll, k, tbl, kind, 1)
}

// indexChainFrom is indexChain with depth levels of the chain already
// walked.
func indexChainFrom(t *Thread, coll Value, k Value, tbl *Table, kind keyKind, depth int) (Value, error) {
	for hops := depth - 1; ; hops++ {
		metaIdx := t.metaGet(coll, metaIndex)
		if metaIdx.IsNil() {
			if tbl != nil {
				return NilValue, nil
			}
			return NilValue, indexError(coll)
		}
		if hops >= maxIndexChainLength {
			return NilValue, fmt.Errorf("'__index' chain too long; possible loop")
		}
		var ok bool
		tbl, ok = metaIdx.TryTable()
		if !ok {
			if gof, isGoFn := metaIdx.iface.(*GoFunction); isGoFn && gof.fastIndex != nil && t.DebugHookFlags&(HookFlagCall|HookFlagReturn) == 0 {
				return callFastIndex(t, gof, coll, k, nil)
			}
			res := t.getTermination1(t.CurrentCont())
			err := Call(t, metaIdx, []Value{coll, k}, res)
			val := res.Get(0)
			t.releaseTermination1(res)
			if err != nil {
				return NilValue, err
			}
			return val, nil
		}
		t.RequireCPU(1)
		coll = metaIdx
		var val Value
		if kind == stringKey {
			val = tbl.getStringWithRuntime(t.Runtime, k)
		} else {
			val = tbl.getWithRuntime(t.Runtime, k)
		}
		if !val.IsNil() {
			return val, nil
		}
	}
}

func indexError(coll Value) error {
	return fmt.Errorf("attempt to index a %s value", coll.CustomTypeName())
}

func callFastIndex(t *Thread, gof *GoFunction, coll Value, k Value, hint *uint16) (Value, error) {
	if err := t.CheckRequiredFlags(gof.safetyFlags); err != nil {
		return NilValue, err
	}
	t.RequireCPU(1)
	t.CheckCanceled()
	if t.goFunctionCallDepth >= maxGoFunctionCallDepth {
		return NilValue, errors.New("stack overflow")
	}
	noYieldAcross := gof.noYieldAcross
	t.goFunctionCallDepth++
	t.totalGoFunctionCallDepth++
	if noYieldAcross {
		t.noYieldDepth++
	}
	val, err := gof.fastIndex(t, coll, k, hint)
	if noYieldAcross {
		t.noYieldDepth--
	}
	t.goFunctionCallDepth--
	t.totalGoFunctionCallDepth--
	t.CheckCanceled()
	return val, err
}

// SetIndex sets the item in a collection for the given key, using the
// '__newindex' metamethod if appropriate.  SetIndex always consumes CPU.
func SetIndex(t *Thread, coll Value, idx Value, val Value) error {
	t.RequireCPU(1)
	kind := keyKindOf(idx)
	tbl, isTable := coll.TryTable()
	if isTable {
		if tbl.frozen {
			return errTableIsReadOnly
		}
		if kind == stringKey {
			if tbl.resetStringWithRuntime(t.Runtime, idx, val) {
				return nil
			}
		} else if !idx.IsNil() && !idx.IsNaN() {
			if tbl.resetWithRuntime(t.Runtime, idx, val) || tbl.setInArrayRoom(t.Runtime, idx, val) {
				return nil
			}
		}
	}
	return setIndexChain(t, coll, idx, val, tbl, kind)
}

// SetIndexString is SetIndex for a key known to be a string, as in field
// assignment.  A string is neither nil nor NaN and is never in the array
// part, and the key comparison needs no call.
func SetIndexString(t *Thread, coll Value, idx Value, val Value) error {
	t.RequireCPU(1)
	tbl, isTable := coll.TryTable()
	if isTable {
		if tbl.frozen {
			return errTableIsReadOnly
		}
		if tbl.resetStringWithRuntime(t.Runtime, idx, val) {
			return nil
		}
	}
	return setIndexChain(t, coll, idx, val, tbl, stringKey)
}

// setIndexChain is the uncommon part of SetIndex: coll[idx] was not already
// set in coll itself (tbl is coll as a table, or nil if coll is not one), so
// the '__newindex' metamethod decides.  Without one the key is inserted into
// the table; a table metamethod is tried in turn, a function one is called.
func setIndexChain(t *Thread, coll Value, idx Value, val Value, tbl *Table, kind keyKind) error {
	for hops := 0; ; hops++ {
		metaNewIndex := t.metaGet(coll, metaNewindex)
		if metaNewIndex.IsNil() {
			if tbl != nil {
				if tbl.frozen {
					return errTableIsReadOnly
				}
				if idx.IsNil() {
					return errTableIndexIsNil
				}
				if idx.IsNaN() {
					return errTableIndexIsNaN
				}
				t.SetTable(tbl, idx, val)
				return nil
			}
			return fmt.Errorf(
				"attempt to index %s value without __newindex", coll.TypeName())
		}
		if hops >= maxIndexChainLength {
			return fmt.Errorf("'__newindex' chain too long; possible loop")
		}
		var ok bool
		tbl, ok = metaNewIndex.TryTable()
		if !ok {
			res := t.getTermination1(t.CurrentCont())
			err := Call(t, metaNewIndex, []Value{coll, idx, val}, res)
			t.releaseTermination1(res)
			return err
		}
		t.RequireCPU(1)
		coll = metaNewIndex
		if tbl.frozen {
			return errTableIsReadOnly
		}
		if kind == stringKey {
			if tbl.resetStringWithRuntime(t.Runtime, idx, val) {
				return nil
			}
		} else if !idx.IsNil() && !idx.IsNaN() {
			if tbl.resetWithRuntime(t.Runtime, idx, val) {
				return nil
			}
		}
	}
}

// Truth returns true if v is neither nil nor a false boolean.
func Truth(v Value) bool {
	if v.IsNil() {
		return false
	}
	b, ok := v.TryBool()
	return !ok || b
}

// Metacall calls the metamethod called method on obj with the given arguments
// args, pushing the result to the continuation next.
func Metacall(t *Thread, obj Value, method string, args []Value, next Cont) (error, bool) {
	if f := t.metaGetS(obj, method); !f.IsNil() {
		return Call(t, f, args, next), true
	}
	return nil, false
}

// metacall is Metacall with the method's id.
func metacall(t *Thread, obj Value, method metaID, args []Value, next Cont) (error, bool) {
	if f := t.metaGet(obj, method); !f.IsNil() {
		return Call(t, f, args, next), true
	}
	return nil, false
}

// Continue tries to continue the value f or else use its '__call'
// metamethod and returns the continuations that needs to be run to get the
// results.
func Continue(t *Thread, f Value, next Cont) (Cont, error) {
	// A function's continuation is made by a direct call for each kind of
	// function, rather than through the Callable interface.  The run loop's
	// call opcodes repeat this switch, and call continueCall for the rest.
	switch c := f.iface.(type) {
	case *Closure:
		return NewLuaCont(t, c, next), nil
	case *GoFunction:
		return NewGoCont(t, c, next), nil
	}
	return continueCall(t, f, next)
}

// continueCall is Continue for a value that is not a function, through its
// __call metamethod.
func continueCall(t *Thread, f Value, next Cont) (Cont, error) {
	// Not callable, need to use __call metamethod
	// Check if we've exceeded the chain limit (Lua 5.5)
	if t.metacallChainDepth >= maxCallChainLength {
		return nil, errors.New("'__call' chain too long")
	}
	// Increment chain depth before recursive call
	t.metacallChainDepth++
	defer func() { t.metacallChainDepth-- }()

	cont, err, ok := metacont(t, f, metaCall, next)
	if !ok {
		return nil, fmt.Errorf("attempt to call a %s value", f.CustomTypeName())
	}
	if cont != nil {
		t.Push1(cont, f)
	}
	return cont, err
}

// Call calls f with arguments args, pushing the results on next.  It may use
// the metamethod '__call' if f is not callable.
func Call(t *Thread, f Value, args []Value, next Cont) error {
	cont, err := Continue(t, f, next)
	if err != nil {
		return err
	}
	t.Push(cont, args...)
	return t.RunContinuation(cont)
}

// Call1 is a convenience method that calls f with arguments args and returns
// exactly one value.
func Call1(t *Thread, f Value, args ...Value) (Value, error) {
	term := t.getTermination1(t.CurrentCont())
	err := Call(t, f, args, term)
	val := term.Get(0)
	t.releaseTermination1(term)
	if err != nil {
		return NilValue, err
	}
	return val, nil
}

func isConcatScalar(v Value) bool {
	switch v.iface.(type) {
	case string, int64, float64:
		return true
	default:
		return false
	}
}

// Concat returns x .. y, possibly calling the '__concat' metamethod.
func Concat(t *Thread, x, y Value) (Value, error) {
	if nx, isStrX := x.stringLen(); isStrX {
		if ny, isStrY := y.stringLen(); isStrY {
			totalLen := nx + ny
			t.RequireCPU(uint64(totalLen/64) + 1)
			t.RequireBytes(totalLen)
			if totalLen <= 7 {
				var bx, by [8]byte
				binary.LittleEndian.PutUint64(bx[:], x.scalar)
				binary.LittleEndian.PutUint64(by[:], y.scalar)
				copy(bx[nx:], by[:ny])
				bx[7] = byte(totalLen)
				return Value{scalar: binary.LittleEndian.Uint64(bx[:]), iface: dummyShortString}, nil
			}
			return StringValue(x.AsString() + y.AsString()), nil
		}
	}
	okx := isConcatScalar(x)
	oky := isConcatScalar(y)
	if okx && oky {
		sx, _ := x.ToString()
		sy, _ := y.ToString()
		totalLen := len(sx) + len(sy)
		t.RequireCPU(uint64(totalLen/64) + 1)
		t.RequireBytes(totalLen)
		return StringValue(sx + sy), nil
	}
	res, err, ok := metabin(t, metaConcat, x, y)
	if ok {
		return res, err
	}
	return NilValue, concatError(x, y, okx, oky)
}

func concatError(x, y Value, okx, oky bool) error {
	var wrongVal Value
	switch {
	case oky:
		wrongVal = x
	case okx:
		wrongVal = y
	default:
		return fmt.Errorf("attempt to concatenate a %s value with a %s value", x.CustomTypeName(), y.CustomTypeName())
	}
	return fmt.Errorf("attempt to concatenate a %s value", wrongVal.CustomTypeName())
}

// plainLen returns the length of v when no metamethod has a say in it: v is
// a string, or a table without a "__len" metamethod.  This is nearly every
// use of the length operator, and it must not pay for the others: calling a
// metamethod takes a continuation to receive its result and a list of
// arguments, both of which were once made before finding out that there was
// nothing to call.
func plainLen(r *Runtime, v Value) (n int64, ok bool) {
	if slen, ok := v.stringLen(); ok {
		return int64(slen), true
	}
	if tbl, ok := v.TryTable(); ok && (tbl.meta == nil || tbl.meta.metaField(r, metaLen).IsNil()) {
		return tbl.lenWithRuntime(r), true
	}
	return 0, false
}

// metaLenValue returns the length of v by calling its "__len" metamethod.
// It is the rest of Len and IntLen, for a v that plainLen gives no length
// for.
func metaLenValue(t *Thread, v Value) (Value, error) {
	res := t.getTermination1(t.CurrentCont())
	err, ok := metacall(t, v, metaLen, []Value{v, v}, res)
	if ok {
		val := res.Get(0)
		t.releaseTermination1(res)
		if err != nil {
			return NilValue, err
		}
		return val, nil
	}
	t.releaseTermination1(res)
	return NilValue, lenError(v)
}

// IntLen returns the length of v as an int64, possibly calling the '__len'
// metamethod.  This is an optimization of Len for an integer output.
func IntLen(t *Thread, v Value) (int64, error) {
	if n, ok := plainLen(t.Runtime, v); ok {
		return n, nil
	}
	res, err := metaLenValue(t, v)
	if err != nil {
		return 0, err
	}
	l, ok := ToInt(res)
	if !ok {
		return l, errors.New("len should return an integer")
	}
	return l, nil
}

// Len returns the length of v, possibly calling the '__len' metamethod.
func Len(t *Thread, v Value) (Value, error) {
	if n, ok := plainLen(t.Runtime, v); ok {
		return IntValue(n), nil
	}
	return metaLenValue(t, v)
}

func lenError(x Value) error {
	return fmt.Errorf("attempt to get length of a %s value", x.CustomTypeName())
}

// SetEnv sets the item in the table t for a string key.  Useful when writing
// libraries
func (r *Runtime) SetEnv(t *Table, name string, v Value) {
	r.SetTable(t, StringValue(name), v)
}

// SetEnvGoFunc sets the item in the table t for a string key to be a GoFunction
// defined by f.  Useful when writing libraries
func (r *Runtime) SetEnvGoFunc(t *Table, name string, f GoFunctionFunc, nArgs int, hasEtc bool, opts ...GoFunctionOption) *GoFunction {
	gof := NewGoFunction(f, name, nArgs, hasEtc, opts...)
	gof.id = r.nextID()
	r.SetTable(t, StringValue(name), FunctionValue(gof))
	return gof
}

// scannerOptions returns scanner options based on the runtime configuration.
func (r *Runtime) scannerOptions() []scanner.Option {
	var opts []scanner.Option
	if r.reservedGlobal {
		opts = append(opts, scanner.WithReservedGlobal())
	}
	return opts
}

// ParseLuaChunk parses a string as a Lua statement and returns the AST.
func (r *Runtime) ParseLuaChunk(name string, source []byte, scannerOptions ...scanner.Option) (stat *ast.BlockStat, statSize uint64, err error) {
	scannerOptions = append(r.scannerOptions(), scannerOptions...)
	s := scanner.New(name, source, scannerOptions...)

	// Account for CPU and memory used to make the AST.  This is an estimate,
	// but statSize is proportional to the size of the source.
	statSize = uint64(len(source))
	r.LinearRequire(4, uint64(len(source))) // 4 is a factor pulled out of thin air

	stat = new(ast.BlockStat)
	*stat, err = parsing.ParseChunk(s)
	if err != nil {
		r.ReleaseMem(statSize)
		var parseErr parsing.Error
		if !errors.As(err, &parseErr) {
			return nil, 0, err
		}
		return nil, 0, NewSyntaxError(name, parseErr)
	}
	return
}

// ParseLuaExp parses a string as a Lua expression and returns the AST.
func (r *Runtime) ParseLuaExp(name string, source []byte, scannerOptions ...scanner.Option) (stat *ast.BlockStat, statSize uint64, err error) {
	scannerOptions = append(r.scannerOptions(), scannerOptions...)
	s := scanner.New(name, source, scannerOptions...)

	// Account for CPU and memory used to make the AST.  This is an estimate,
	// but statSize is proportional to the size of the source.
	statSize = uint64(len(source))
	r.LinearRequire(4, uint64(len(source))) // 4 is a factor pulled out of thin air

	exp, err := parsing.ParseExp(s)
	if err != nil {
		r.ReleaseMem(statSize)
		var parseErr parsing.Error
		if !errors.As(err, &parseErr) {
			return nil, 0, err
		}
		return nil, 0, NewSyntaxError(name, parseErr)
	}
	stat = new(ast.BlockStat)
	*stat = ast.NewBlockStat(nil, []ast.ExpNode{exp})
	return
}

func (r *Runtime) compileLuaStat(name string, stat *ast.BlockStat, statSize uint64) (*code.Unit, uint64, error) {
	// In any event the AST goes out of scope when leaving this function
	defer func() { r.ReleaseMem(statSize) }()

	// Account for CPU and memory needed to compile the AST to IR.  This is an
	// estimate, but constsSize is proportional to the size of the AST.
	constsSize := statSize
	r.LinearRequire(4, constsSize) // 4 is a factor pulled out of thin air

	// The IR consts go out of scope when we leave the function
	defer r.ReleaseMem(constsSize)

	// Compile ast to ir
	kidx, constants, err := astcomp.CompileLuaChunk(name, *stat)

	// We no longer need the AST (whether that succeeded or not)
	r.ReleaseMem(statSize)

	if err != nil {
		return nil, 0, fmt.Errorf("%s:%s", name, err)
	}

	statSize = 0 // So that the deferred function above doesn't release the memory again.

	// Account for CPU and memory needed to compile IR to a code unit.  This is
	// an estimate, but unitSize is proportional to the size of the IR consts.
	unitSize := constsSize
	r.LinearRequire(4, unitSize) // 4 is a factor pulled out of thin air

	unit, err := ircomp.CompileUnit(name, kidx, constants)
	if err != nil {
		r.ReleaseMem(unitSize)
		return nil, 0, err
	}

	// We no longer need the constants
	return unit, unitSize, nil
}

func (r *Runtime) CompileLuaChunkOrExp(name string, source []byte, scannerOptions ...scanner.Option) (unit *code.Unit, sz uint64, err error) {
	var statErr error
	stat, statSize, expErr := r.ParseLuaExp(name, source, scannerOptions...)
	if expErr != nil {
		stat, statSize, statErr = r.ParseLuaChunk(name, source, scannerOptions...)
	}
	if expErr != nil && statErr != nil {
		// If parsing as expression or chunk failed, then try to return the error that showed the most parsing
		expSyntaxErr, okExp := AsSyntaxError(expErr)
		statSyntaxErr, okStat := AsSyntaxError(statErr)
		switch {
		case !okStat:
			err = expErr
		case !okExp:
			err = statErr
		case expSyntaxErr.Err.Got.Offset >= statSyntaxErr.Err.Got.Offset:
			err = expErr
		default:
			err = statErr
		}
		return
	}
	return r.compileLuaStat(name, stat, statSize)
}

// CompileLuaChunk parses and compiles the source as a Lua Chunk and returns the
// compile code Unit.
func (r *Runtime) CompileLuaChunk(name string, source []byte, scannerOptions ...scanner.Option) (*code.Unit, uint64, error) {
	stat, statSize, err := r.ParseLuaChunk(name, source, scannerOptions...)
	if err != nil {
		return nil, 0, err
	}
	return r.compileLuaStat(name, stat, statSize)
}

// CompileAndLoadLuaChunk parses, compiles and loads a Lua chunk from source and
// returns the closure that runs the chunk in the given global environment.
func (r *Runtime) CompileAndLoadLuaChunkOrExp(name string, source []byte, env Value, scannerOptions ...scanner.Option) (*Closure, error) {
	unit, unitSize, err := r.CompileLuaChunkOrExp(name, source, scannerOptions...)
	defer r.ReleaseMem(unitSize)
	if err != nil {
		return nil, err
	}
	return r.LoadLuaUnit(unit, env), nil
}

// CompileAndLoadLuaChunk parses, compiles and loads a Lua chunk from source and
// returns the closure that runs the chunk in the given global environment.
func (r *Runtime) CompileAndLoadLuaChunk(name string, source []byte, env Value, scannerOptions ...scanner.Option) (*Closure, error) {
	unit, unitSize, err := r.CompileLuaChunk(name, source, scannerOptions...)
	defer r.ReleaseMem(unitSize)
	if err != nil {
		return nil, err
	}
	return r.LoadLuaUnit(unit, env), nil
}

// LoadFromSourceOrCode loads the given source, compiling it if it is source
// code or unmarshaling it if it is dumped code.  It returns the closure that
// runs the chunk in the given global environment.
func (r *Runtime) LoadFromSourceOrCode(name string, source []byte, mode string, env Value, stripComment bool) (*Closure, error) {
	canBeText := strings.IndexByte(mode, 't') >= 0
	firstLineSkipped := false
	if stripComment {
		source, firstLineSkipped = stripFirstLineComment(source)
	}
	if !canBeText {
		return nil, errors.New("attempt to load a text chunk")
	}
	var opts []scanner.Option
	if firstLineSkipped {
		opts = append(opts, scanner.WithStartLine(2))
	}
	return r.CompileAndLoadLuaChunk(name, source, env, opts...)
}

func stripFirstLineComment(chunk []byte) ([]byte, bool) {
	// Skip BOM
	if bytes.HasPrefix(chunk, []byte{0xEF, 0xBB, 0xBF}) {
		chunk = chunk[3:]
	}
	if len(chunk) == 0 || chunk[0] != '#' {
		return chunk, false
	}
	for i, b := range chunk {
		if b == '\n' || b == '\r' {
			return chunk[i+1:], true
		}
	}
	return nil, true
}

func metacont(t *Thread, obj Value, method metaID, next Cont) (Cont, error, bool) {
	f := t.metaGet(obj, method)
	if f.IsNil() {
		return nil, nil, false
	}
	cont, err := Continue(t, f, next)
	if err != nil {
		return nil, err, true
	}
	return cont, nil, true
}

func metabin(t *Thread, f metaID, x Value, y Value) (Value, error, bool) {
	xy := []Value{x, y}
	res := t.getTermination1(t.CurrentCont())
	err, ok := metacall(t, x, f, xy, res)
	if !ok {
		err, ok = metacall(t, y, f, xy, res)
	}
	if ok {
		val := res.Get(0)
		t.releaseTermination1(res)
		return val, err, true
	}
	t.releaseTermination1(res)
	return NilValue, nil, false
}

func metaun(t *Thread, f metaID, x Value) (Value, error, bool) {
	res := t.getTermination1(t.CurrentCont())
	err, ok := metacall(t, x, f, []Value{x, x}, res)
	if ok {
		val := res.Get(0)
		t.releaseTermination1(res)
		return val, err, true
	}
	t.releaseTermination1(res)
	return NilValue, nil, false
}
