package utf8lib

import (
	"errors"
	"fmt"
	"math"
	"unicode/utf8"

	"github.com/cafecito-games/luascript/internal/luastrings"
	rt "github.com/cafecito-games/luascript/internal/runtime"
)

var (
	codesStrictIterator = rt.NewGoFunction(codesStrictIteratorF, "codesiterator", 2, false, rt.NoYieldAcross)
	codesLaxIterator    = rt.NewGoFunction(codesLaxIteratorF, "codesiterator", 2, false, rt.NoYieldAcross)
)

// codesStrictIterator and codesLaxIterator are shared across runtimes, so their
// compliance is declared once at package initialization to avoid concurrent writes.
func init() {
	rt.SolemnlyDeclareCompliance(
		rt.ComplyCpuSafe|rt.ComplyMemSafe|rt.ComplyTimeSafe|rt.ComplyIoSafe,
		codesStrictIterator,
		codesLaxIterator,
	)
}

// Load creates and returns the frozen Lua utf8 standard library.
func Load(r *rt.Runtime) *rt.Table {
	pkg := rt.NewTable()
	r.SetEnv(pkg, "charpattern", rt.StringValue("[\x00-\x7F\xC2-\xFD][\x80-\xBF]*"))

	rt.SolemnlyDeclareCompliance(
		rt.ComplyCpuSafe|rt.ComplyMemSafe|rt.ComplyTimeSafe|rt.ComplyIoSafe,

		r.SetEnvGoFunc(pkg, "char", char, 0, true, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "codes", codes, 2, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "codepoint", codepoint, 4, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "len", lenf, 4, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "offset", offset, 3, false, rt.NoYieldAcross),
	)

	pkg.Freeze()
	return pkg
}

func chargeStringConversionCPU(t *rt.Thread, value rt.Value) {
	if s, ok := value.TryString(); ok {
		t.RequireCPU(uint64(len(s)/64 + 1))
	}
}

func intArg(t *rt.Thread, c *rt.GoCont, index int) (int64, error) {
	chargeStringConversionCPU(t, c.Arg(index))
	return c.IntArg(index)
}

func isContinuationByte(b byte) bool {
	return b&0xC0 == 0x80
}

func char(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	runes := c.Etc()
	maxLen := len(runes) * luastrings.UTFMax
	t.RequireBytes(maxLen)
	buf := make([]byte, maxLen)
	cur := buf
	bufLen := 0
	t.RequireCPU(uint64(len(runes)))
	for i, r := range runes {
		chargeStringConversionCPU(t, r)
		n, ok := rt.ToInt(r)
		if !ok {
			t.ReleaseBytes(maxLen)
			return nil, fmt.Errorf("#%d should be an integer", i+1)
		}
		if n < 0 || n > math.MaxInt32 {
			t.ReleaseBytes(maxLen)
			return nil, fmt.Errorf("#%d value out of range", i+1)
		}
		sz := luastrings.UTF8EncodeInt32(cur, int32(n))
		cur = cur[sz:]
		bufLen += sz
	}
	t.ReleaseBytes(maxLen - bufLen)
	return c.PushingNext1(t.Runtime, rt.StringValue(string(buf[:bufLen]))), nil
}

func codesStrictIteratorF(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	return codesIterator(t, c, false)
}

func codesLaxIteratorF(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	return codesIterator(t, c, true)
}

func codesIterator(t *rt.Thread, c *rt.GoCont, lax bool) (rt.Cont, error) {
	if err := c.CheckNArgs(2); err != nil {
		return nil, err
	}
	s, err := c.StringArg(0)
	if err != nil {
		return nil, err
	}
	var position int64
	if !c.Arg(1).IsNil() {
		position, err = intArg(t, c, 1)
		if err != nil {
			return nil, err
		}
	}
	next := c.Next()
	t.RequireCPU(1)
	if position < 0 || position >= int64(len(s)) {
		return next, nil
	}
	index := int(position)
	if index > 0 {
		for index < len(s) && isContinuationByte(s[index]) {
			t.RequireCPU(1)
			index++
		}
	}
	if index >= len(s) {
		return next, nil
	}
	decode := luastrings.GetDecodeRuneInString(lax)
	r, size := decode(s[index:])
	if r == utf8.RuneError && size <= 1 {
		return nil, errInvalidCode
	}
	if index+size < len(s) && isContinuationByte(s[index+size]) {
		return nil, errInvalidCode
	}
	t.Push1(next, rt.IntValue(int64(index+1)))
	t.Push1(next, rt.IntValue(int64(r)))
	return next, nil
}

func codes(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	s, err := c.StringArg(0)
	if err != nil {
		return nil, err
	}
	lax := c.NArgs() >= 2 && rt.Truth(c.Arg(1))
	if len(s) > 0 && isContinuationByte(s[0]) {
		return nil, errInvalidCode
	}
	iterator := codesStrictIterator
	if lax {
		iterator = codesLaxIterator
	}
	state := c.Arg(0)
	if state.Type() != rt.StringType {
		t.RequireBytes(len(s))
		state = rt.StringValue(s)
	}
	return c.PushingNext(t.Runtime, rt.FunctionValue(iterator), state, rt.IntValue(0)), nil
}

func codepoint(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	var startArg int64 = 1
	s, err := c.StringArg(0)
	if err == nil && c.NArgs() >= 2 && !c.Arg(1).IsNil() {
		startArg, err = intArg(t, c, 1)
	}
	endArg := startArg
	if err == nil && c.NArgs() >= 3 && !c.Arg(2).IsNil() {
		endArg, err = intArg(t, c, 2)
	}
	lax := c.NArgs() >= 4 && rt.Truth(c.Arg(3))
	if err != nil {
		return nil, err
	}
	decode := luastrings.GetDecodeRuneInString(lax)
	next := c.Next()
	startIndex := luastrings.StringNormPos(s, rt.ClampToInt(startArg))
	if startIndex < 1 {
		return nil, errCodepointOutOfBounds
	}
	endIndex := luastrings.StringNormPos(s, rt.ClampToInt(endArg))
	if endIndex > len(s) {
		return nil, errCodepointOutOfBounds
	}
	for k := startIndex - 1; k < endIndex; {
		t.RequireCPU(1)
		r, size := decode(s[k:])
		if r == utf8.RuneError && size <= 1 {
			return nil, errInvalidCode
		}
		t.Push1(next, rt.IntValue(int64(r)))
		k += size
	}
	return next, nil
}

func lenf(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	var startArg int64 = 1
	s, err := c.StringArg(0)
	if err == nil && c.NArgs() >= 2 && !c.Arg(1).IsNil() {
		startArg, err = intArg(t, c, 1)
	}
	var endArg int64 = -1
	if err == nil && c.NArgs() >= 3 && !c.Arg(2).IsNil() {
		endArg, err = intArg(t, c, 2)
	}
	lax := c.NArgs() >= 4 && rt.Truth(c.Arg(3))
	if err != nil {
		return nil, err
	}
	var (
		decode     = luastrings.GetDecodeRuneInString(lax)
		next       = c.Next()
		startIndex = luastrings.StringNormPos(s, rt.ClampToInt(startArg))
		endIndex   = luastrings.StringNormPos(s, rt.ClampToInt(endArg))
		count      int64
	)
	if startIndex <= 0 || startIndex > len(s)+1 {
		return nil, errInitialPositionOutOfBounds
	}
	if endIndex > len(s) {
		return nil, errFinalPositionOutOfBounds
	}
	for k := startIndex - 1; k < endIndex; {
		t.RequireCPU(1)
		r, size := decode(s[k:])
		if r == utf8.RuneError && size <= 1 {
			t.Push1(next, rt.NilValue)
			t.Push1(next, rt.IntValue(int64(k+1)))
			return next, nil
		}
		k += size
		count++
	}
	t.Push1(next, rt.IntValue(count))
	return next, nil
}

func offset(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.CheckNArgs(2); err != nil {
		return nil, err
	}
	var step int64
	s, err := c.StringArg(0)
	if err == nil {
		step, err = intArg(t, c, 1)
	}
	var initialPosition int64 = 1
	if step < 0 {
		initialPosition = int64(len(s) + 1)
	}
	if err == nil && c.NArgs() >= 3 && !c.Arg(2).IsNil() {
		initialPosition, err = intArg(t, c, 2)
	}
	if err != nil {
		return nil, err
	}
	index := luastrings.StringNormPos(s, rt.ClampToInt(initialPosition)) - 1
	if index < 0 || index > len(s) {
		return nil, errPositionOutOfBounds
	}
	if step == 0 {
		// Locate the starting position of the current code point.
		for index > 0 && index < len(s) && isContinuationByte(s[index]) {
			t.RequireCPU(1)
			index--
		}
	} else {
		if index < len(s) && isContinuationByte(s[index]) {
			return nil, errors.New("initial position is a continuation byte")
		}
		if step > 0 {
			step--
			for step > 0 && index < len(s) {
				t.RequireCPU(1)
				index++
				for index < len(s) && isContinuationByte(s[index]) {
					t.RequireCPU(1)
					index++
				}
				step--
			}
		} else {
			for step < 0 && index > 0 {
				t.RequireCPU(1)
				index--
				for index > 0 && isContinuationByte(s[index]) {
					t.RequireCPU(1)
					index--
				}
				step++
			}
		}
	}
	if step != 0 {
		return c.PushingNext1(t.Runtime, rt.NilValue), nil
	}
	startPosition := int64(index + 1)
	endPosition := startPosition
	if index < len(s) && s[index]&0x80 != 0 {
		if isContinuationByte(s[index]) {
			return nil, errors.New("initial position is a continuation byte")
		}
		for index+1 < len(s) && isContinuationByte(s[index+1]) {
			t.RequireCPU(1)
			index++
		}
		endPosition = int64(index + 1)
	}
	return c.PushingNext(t.Runtime, rt.IntValue(startPosition), rt.IntValue(endPosition)), nil
}

var errInvalidCode = errors.New("invalid UTF-8 code")

// Reference Lua uses a different message in each of these functions, and the
// official test suite matches on the exact text, so they are kept distinct
// rather than folded into one error. See lutf8lib.c in the Lua 5.5.0 sources:
// utf8.codepoint reports "out of bounds" for both bounds, utf8.len
// distinguishes the initial and final position, and utf8.offset reports a
// single position.
var errCodepointOutOfBounds = errors.New("out of bounds")
var errInitialPositionOutOfBounds = errors.New("initial position out of bounds")
var errFinalPositionOutOfBounds = errors.New("final position out of bounds")
var errPositionOutOfBounds = errors.New("position out of bounds")
