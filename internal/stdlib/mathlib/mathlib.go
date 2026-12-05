package mathlib

import (
	"errors"
	"math"

	rt "github.com/cafecito-games/luascript/internal/runtime"
)

const (
	// minInt64Float is -2^63, which is exactly representable as float64.
	minInt64Float = float64(math.MinInt64)
	// maxInt64Float is 2^63 (math.MaxInt64 rounds up to 2^63 in float64).
	maxInt64Float = float64(math.MaxInt64)
)

// Load creates and returns the frozen, deterministic Lua math standard library.
func Load(r *rt.Runtime) *rt.Table {
	pkg := rt.NewTable()
	r.SetEnv(pkg, "huge", rt.FloatValue(math.Inf(1)))
	r.SetEnv(pkg, "maxinteger", rt.IntValue(math.MaxInt64))
	r.SetEnv(pkg, "mininteger", rt.IntValue(math.MinInt64))
	r.SetEnv(pkg, "pi", rt.FloatValue(math.Pi))

	rt.SolemnlyDeclareCompliance(
		rt.ComplyCpuSafe|rt.ComplyMemSafe|rt.ComplyTimeSafe|rt.ComplyIoSafe,

		r.SetEnvGoFunc(pkg, "abs", abs, 1, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "acos", acos, 1, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "asin", asin, 1, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "atan", atan, 2, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "ceil", ceil, 1, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "cos", cos, 1, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "deg", deg, 1, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "exp", exp, 1, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "floor", floor, 1, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "fmod", fmod, 2, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "frexp", frexp, 1, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "ldexp", ldexp, 2, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "log", log, 2, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "max", max, 1, true, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "min", min, 1, true, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "modf", modf, 1, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "rad", rad, 1, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "random", random, 3, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "randomseed", randomseed, 2, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "sin", sin, 1, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "sqrt", sqrt, 1, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "tan", tan, 1, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "tointeger", tointeger, 1, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "type", typef, 1, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "ult", ult, 2, false, rt.NoYieldAcross),
	)

	pkg.Freeze()
	return pkg
}

func chargeStringConversionCPU(t *rt.Thread, value rt.Value) {
	if s, ok := value.TryString(); ok {
		t.RequireCPU(uint64(len(s)/64 + 1))
	}
}

func floatArg(t *rt.Thread, c *rt.GoCont, index int) (float64, error) {
	chargeStringConversionCPU(t, c.Arg(index))
	return c.FloatArg(index)
}

func intArg(t *rt.Thread, c *rt.GoCont, index int) (int64, error) {
	chargeStringConversionCPU(t, c.Arg(index))
	return c.IntArg(index)
}

// integralFloatValue converts an integral float64 into an integer Value when it
// fits losslessly in int64, guarded explicitly so 2.0^63 stays a float on both
// ARM64 and x86-64.
func integralFloatValue(f float64) rt.Value {
	if f >= minInt64Float && f < maxInt64Float {
		n := int64(f)
		if float64(n) == f {
			return rt.IntValue(n)
		}
	}
	return rt.FloatValue(f)
}

func abs(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	next := c.Next()
	if n, ok := c.Arg(0).TryInt(); ok {
		if n < 0 {
			n = -n
		}
		t.Push1(next, rt.IntValue(n))
		return next, nil
	}
	f, err := floatArg(t, c, 0)
	if err != nil {
		return nil, err
	}
	t.Push1(next, rt.FloatValue(math.Abs(f)))
	return next, nil
}

func acos(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	x, err := floatArg(t, c, 0)
	if err != nil {
		return nil, err
	}
	y := rt.FloatValue(math.Acos(x))
	return c.PushingNext1(t.Runtime, y), nil
}

func asin(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	x, err := floatArg(t, c, 0)
	if err != nil {
		return nil, err
	}
	y := rt.FloatValue(math.Asin(x))
	return c.PushingNext1(t.Runtime, y), nil
}

func atan(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	y, err := floatArg(t, c, 0)
	if err != nil {
		return nil, err
	}
	var x float64 = 1
	if c.NArgs() >= 2 && !c.Arg(1).IsNil() {
		x, err = floatArg(t, c, 1)
		if err != nil {
			return nil, err
		}
	}
	z := rt.FloatValue(math.Atan2(y, x))
	return c.PushingNext1(t.Runtime, z), nil
}

func ceil(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	next := c.Next()
	if n, ok := c.Arg(0).TryInt(); ok {
		t.Push1(next, rt.IntValue(n))
		return next, nil
	}
	f, err := floatArg(t, c, 0)
	if err != nil {
		return nil, err
	}
	t.Push1(next, integralFloatValue(math.Ceil(f)))
	return next, nil
}

func cos(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	x, err := floatArg(t, c, 0)
	if err != nil {
		return nil, err
	}
	y := rt.FloatValue(math.Cos(x))
	return c.PushingNext1(t.Runtime, y), nil
}

func deg(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	x, err := floatArg(t, c, 0)
	if err != nil {
		return nil, err
	}
	y := rt.FloatValue(x * (180 / math.Pi))
	return c.PushingNext1(t.Runtime, y), nil
}

func exp(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	x, err := floatArg(t, c, 0)
	if err != nil {
		return nil, err
	}
	y := rt.FloatValue(math.Exp(x))
	return c.PushingNext1(t.Runtime, y), nil
}

func floor(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	next := c.Next()
	if n, ok := c.Arg(0).TryInt(); ok {
		t.Push1(next, rt.IntValue(n))
		return next, nil
	}
	f, err := floatArg(t, c, 0)
	if err != nil {
		return nil, err
	}
	t.Push1(next, integralFloatValue(math.Floor(f)))
	return next, nil
}

func fmod(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.CheckNArgs(2); err != nil {
		return nil, err
	}
	if xInt, ok := c.Arg(0).TryInt(); ok {
		if yInt, ok := c.Arg(1).TryInt(); ok {
			if yInt == 0 {
				return nil, errors.New("#2 must not be zero")
			}
			if yInt == -1 {
				return c.PushingNext1(t.Runtime, rt.IntValue(0)), nil
			}
			return c.PushingNext1(t.Runtime, rt.IntValue(xInt%yInt)), nil
		}
	}
	xFloat, err := floatArg(t, c, 0)
	if err != nil {
		return nil, err
	}
	yFloat, err := floatArg(t, c, 1)
	if err != nil {
		return nil, err
	}
	return c.PushingNext1(t.Runtime, rt.FloatValue(math.Mod(xFloat, yFloat))), nil
}

func log(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	x, err := floatArg(t, c, 0)
	if err != nil {
		return nil, err
	}
	var y float64
	if c.NArgs() >= 2 && !c.Arg(1).IsNil() {
		base, err := floatArg(t, c, 1)
		if err != nil {
			return nil, err
		}
		switch base {
		case 2:
			y = math.Log2(x)
		case 10:
			y = math.Log10(x)
		default:
			y = math.Log(x) / math.Log(base)
		}
	} else {
		y = math.Log(x)
	}
	return c.PushingNext1(t.Runtime, rt.FloatValue(y)), nil
}

func max(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	x := c.Arg(0)
	for _, y := range c.Etc() {
		t.RequireCPU(1)
		lt, err := rt.Lt(t, x, y)
		if err != nil {
			return nil, err
		}
		if lt {
			x = y
		}
	}
	return c.PushingNext1(t.Runtime, x), nil
}

func min(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	x := c.Arg(0)
	for _, y := range c.Etc() {
		t.RequireCPU(1)
		lt, err := rt.Lt(t, y, x)
		if err != nil {
			return nil, err
		}
		if lt {
			x = y
		}
	}
	return c.PushingNext1(t.Runtime, x), nil
}

func modf(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	next := c.Next()
	if n, ok := c.Arg(0).TryInt(); ok {
		t.Push1(next, rt.IntValue(n))
		t.Push1(next, rt.FloatValue(0))
		return next, nil
	}
	x, err := floatArg(t, c, 0)
	if err != nil {
		return nil, err
	}
	var intPart, fracPart float64
	if math.IsInf(x, 0) {
		intPart, fracPart = x, 0
	} else {
		intPart, fracPart = math.Modf(x)
		if x == intPart {
			fracPart = 0
		}
	}
	t.Push1(next, integralFloatValue(intPart))
	t.Push1(next, rt.FloatValue(fracPart))
	return next, nil
}

func rad(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	x, err := floatArg(t, c, 0)
	if err != nil {
		return nil, err
	}
	y := rt.FloatValue(x * (math.Pi / 180))
	return c.PushingNext1(t.Runtime, y), nil
}

func random(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	switch c.NArgs() {
	case 0:
		return c.PushingNext1(t.Runtime, rt.FloatValue(t.RandomFloat())), nil
	case 1:
		upper, err := intArg(t, c, 0)
		if err != nil {
			return nil, err
		}
		if upper == 0 {
			return c.PushingNext1(t.Runtime, rt.IntValue(int64(t.NextRandomUint64()))), nil
		}
		if upper < 1 {
			return nil, errors.New("#1 interval is empty")
		}
		span := uint64(upper) - 1
		offset := t.RandomUint64Range(span)
		return c.PushingNext1(t.Runtime, rt.IntValue(int64(offset+1))), nil
	case 2:
		lower, err := intArg(t, c, 0)
		if err != nil {
			return nil, err
		}
		upper, err := intArg(t, c, 1)
		if err != nil {
			return nil, err
		}
		if upper < lower {
			return nil, errors.New("#1 interval is empty")
		}
		span := uint64(upper) - uint64(lower)
		offset := t.RandomUint64Range(span)
		return c.PushingNext1(t.Runtime, rt.IntValue(int64(offset+uint64(lower)))), nil
	default:
		return nil, errors.New("wrong number of arguments")
	}
}

func randomseed(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	var first, second int64
	if c.NArgs() == 0 {
		first = int64(t.NextRandomUint64())
		second = int64(t.NextRandomUint64())
	} else {
		var err error
		first, err = intArg(t, c, 0)
		if err != nil {
			return nil, err
		}
		if c.NArgs() >= 2 && !c.Arg(1).IsNil() {
			second, err = intArg(t, c, 1)
			if err != nil {
				return nil, err
			}
		}
	}
	t.SeedRandom(uint64(first), uint64(second))
	return c.PushingNext(t.Runtime, rt.IntValue(first), rt.IntValue(second)), nil
}

func sin(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	x, err := floatArg(t, c, 0)
	if err != nil {
		return nil, err
	}
	y := rt.FloatValue(math.Sin(x))
	return c.PushingNext1(t.Runtime, y), nil
}

func sqrt(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	x, err := floatArg(t, c, 0)
	if err != nil {
		return nil, err
	}
	y := rt.FloatValue(math.Sqrt(x))
	return c.PushingNext1(t.Runtime, y), nil
}

func tan(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	x, err := floatArg(t, c, 0)
	if err != nil {
		return nil, err
	}
	y := rt.FloatValue(math.Tan(x))
	return c.PushingNext1(t.Runtime, y), nil
}

func tointeger(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	n, err := intArg(t, c, 0)
	if err != nil {
		return c.PushingNext1(t.Runtime, rt.NilValue), nil
	}
	return c.PushingNext1(t.Runtime, rt.IntValue(n)), nil
}

func typef(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	var numberType rt.Value
	switch c.Arg(0).NumberType() {
	case rt.IntType:
		numberType = rt.StringValue("integer")
	case rt.FloatType:
		numberType = rt.StringValue("float")
	}
	return c.PushingNext1(t.Runtime, numberType), nil
}

func ult(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.CheckNArgs(2); err != nil {
		return nil, err
	}
	x, err := intArg(t, c, 0)
	var y int64
	if err == nil {
		y, err = intArg(t, c, 1)
	}
	if err != nil {
		return nil, err
	}
	lt := rt.BoolValue(uint64(x) < uint64(y))
	return c.PushingNext1(t.Runtime, lt), nil
}

func frexp(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	x, err := floatArg(t, c, 0)
	if err != nil {
		return nil, err
	}
	mantissa, exponent := math.Frexp(x)
	return c.PushingNext(t.Runtime, rt.FloatValue(mantissa), rt.IntValue(int64(exponent))), nil
}

func ldexp(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.CheckNArgs(2); err != nil {
		return nil, err
	}
	x, err := floatArg(t, c, 0)
	if err != nil {
		return nil, err
	}
	exponent, err := intArg(t, c, 1)
	if err != nil {
		return nil, err
	}
	return c.PushingNext1(t.Runtime, rt.FloatValue(ldexpSaturating(x, exponent))), nil
}

// maxLdexpExp bounds the exponent passed to math.Ldexp. It is far beyond the
// 2098 binary orders of magnitude between the smallest subnormal and the
// largest float64, so any larger exponent gives the same 0 or Inf result.
const maxLdexpExp = 1 << 16

// ldexpSaturating is math.Ldexp for a Lua integer exponent. The exponent is
// bounded first because math.Ldexp's own exponent arithmetic overflows near
// math.MaxInt and math.MinInt (math.Ldexp(2, math.MaxInt) returns 0, not
// +Inf), and because int(e) would wrap where int is 32 bits.
func ldexpSaturating(x float64, exponent int64) float64 {
	if exponent > maxLdexpExp {
		return math.Ldexp(x, maxLdexpExp)
	}
	if exponent < -maxLdexpExp {
		return math.Ldexp(x, -maxLdexpExp)
	}
	return math.Ldexp(x, int(exponent))
}
