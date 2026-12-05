package stringlib

import (
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/cafecito-games/luascript/internal/luastrings"
	rt "github.com/cafecito-games/luascript/internal/runtime"
)

// Load creates and returns the frozen Lua string standard library and registers
// a frozen string metatable on r.
func Load(r *rt.Runtime) *rt.Table {
	pkg := rt.NewTable()
	pkgVal := rt.TableValue(pkg)
	cache := newPatternCache(r.ResetGeneration())

	rt.SolemnlyDeclareCompliance(
		rt.ComplyCpuSafe|rt.ComplyMemSafe|rt.ComplyTimeSafe|rt.ComplyIoSafe,

		r.SetEnvGoFunc(pkg, "byte", bytef, 3, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "char", char, 0, true, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "find", cache.find, 4, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "gmatch", cache.gmatch, 3, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "gsub", cache.gsub, 4, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "len", lenf, 1, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "lower", lower, 1, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "match", cache.match, 3, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "upper", upper, 1, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "rep", rep, 3, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "reverse", reverse, 1, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "sub", sub, 3, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "format", format, 1, true, rt.NoYieldAcross),
	)

	pkg.Freeze()

	stringMeta := rt.NewTable()
	r.SetEnv(stringMeta, "__index", pkgVal)

	rt.SolemnlyDeclareCompliance(
		rt.ComplyCpuSafe|rt.ComplyMemSafe|rt.ComplyTimeSafe|rt.ComplyIoSafe,

		r.SetEnvGoFunc(stringMeta, "__add", string__add, 2, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(stringMeta, "__sub", string__sub, 2, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(stringMeta, "__mul", string__mul, 2, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(stringMeta, "__div", string__div, 2, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(stringMeta, "__idiv", string__idiv, 2, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(stringMeta, "__mod", string__mod, 2, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(stringMeta, "__pow", string__pow, 2, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(stringMeta, "__unm", string__unm, 1, false, rt.NoYieldAcross),
	)
	stringMeta.Freeze()
	r.SetStringMeta(stringMeta)

	return pkg
}

func maxpos(i, j int) int {
	if i > j {
		return i
	}
	return j
}

func minpos(i, j int) int {
	if i < j {
		return i
	}
	return j
}

func bytef(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	s, err := c.StringArg(0)
	if err != nil {
		return nil, err
	}
	i, j := 1, 1
	if c.NArgs() >= 2 && !c.Arg(1).IsNil() {
		ii, err := intArg(t, c, 1)
		if err != nil {
			return nil, err
		}
		i = luastrings.StringNormPos(s, rt.ClampToInt(ii))
		j = i
	}
	if c.NArgs() >= 3 && !c.Arg(2).IsNil() {
		jj, err := intArg(t, c, 2)
		if err != nil {
			return nil, err
		}
		j = luastrings.StringNormPos(s, rt.ClampToInt(jj))
	}
	next := c.Next()
	i = maxpos(1, i)
	j = minpos(len(s), j)
	if i <= j {
		t.RequireCPU(uint64(j - i + 1))
	}
	for i <= j {
		t.Push1(next, rt.IntValue(int64(s[i-1])))
		i++
	}
	return next, nil
}

func char(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	vals := c.Etc()
	t.RequireCPU(uint64(len(vals) + 1))
	t.RequireBytes(len(vals))
	buf := make([]byte, len(vals))
	for i, v := range vals {
		chargeStringConversionCPU(t, v)
		x, ok := rt.ToInt(v)
		if !ok {
			t.ReleaseBytes(len(vals))
			return nil, errors.New("arguments must be integers")
		}
		if x < 0 || x > 255 {
			t.ReleaseBytes(len(vals))
			return nil, fmt.Errorf("#%d out of range", i+1)
		}
		buf[i] = byte(x)
	}
	return c.PushingNext1(t.Runtime, rt.StringValue(string(buf))), nil
}

func lenf(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	s, err := c.StringArg(0)
	if err != nil {
		return nil, err
	}
	return c.PushingNext1(t.Runtime, rt.IntValue(int64(len(s)))), nil
}

func lower(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	s, err := c.StringArg(0)
	if err != nil {
		return nil, err
	}
	t.RequireCPU(uint64(len(s)/16 + 1))
	firstUpper := -1
	for i := 0; i < len(s); i++ {
		if s[i] >= 'A' && s[i] <= 'Z' {
			firstUpper = i
			break
		}
	}
	if firstUpper < 0 {
		if c.Arg(0).Type() == rt.StringType {
			return c.PushingNext1(t.Runtime, c.Arg(0)), nil
		}
		t.RequireBytes(len(s))
		return c.PushingNext1(t.Runtime, rt.StringValue(s)), nil
	}
	t.RequireBytes(len(s))
	var builder strings.Builder
	builder.Grow(len(s))
	builder.WriteString(s[:firstUpper])
	for i := firstUpper; i < len(s); i++ {
		b := s[i]
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		builder.WriteByte(b)
	}
	return c.PushingNext1(t.Runtime, rt.StringValue(builder.String())), nil
}

func upper(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	s, err := c.StringArg(0)
	if err != nil {
		return nil, err
	}
	t.RequireCPU(uint64(len(s)/16 + 1))
	firstLower := -1
	for i := 0; i < len(s); i++ {
		if s[i] >= 'a' && s[i] <= 'z' {
			firstLower = i
			break
		}
	}
	if firstLower < 0 {
		if c.Arg(0).Type() == rt.StringType {
			return c.PushingNext1(t.Runtime, c.Arg(0)), nil
		}
		t.RequireBytes(len(s))
		return c.PushingNext1(t.Runtime, rt.StringValue(s)), nil
	}
	t.RequireBytes(len(s))
	var builder strings.Builder
	builder.Grow(len(s))
	builder.WriteString(s[:firstLower])
	for i := firstLower; i < len(s); i++ {
		b := s[i]
		if b >= 'a' && b <= 'z' {
			b -= 'a' - 'A'
		}
		builder.WriteByte(b)
	}
	return c.PushingNext1(t.Runtime, rt.StringValue(builder.String())), nil
}

// errRepTooLarge matches reference Lua's message for a string.rep result that
// cannot be represented; the official test suite matches on its text.
var errRepTooLarge = errors.New("resulting string too large")

func rep(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.CheckNArgs(2); err != nil {
		return nil, err
	}
	s, err := c.StringArg(0)
	if err != nil {
		return nil, err
	}
	countArg, err := intArg(t, c, 1)
	if err != nil {
		return nil, err
	}
	var separator string
	if c.NArgs() >= 3 && !c.Arg(2).IsNil() {
		separator, err = c.StringArg(2)
		if err != nil {
			return nil, err
		}
	}
	n := rt.ClampToInt(countArg)
	if n <= 0 {
		return c.PushingNext1(t.Runtime, rt.StringValue("")), nil
	}
	if n == 1 {
		if c.Arg(0).Type() == rt.StringType {
			return c.PushingNext1(t.Runtime, c.Arg(0)), nil
		}
		t.RequireBytes(len(s))
		return c.PushingNext1(t.Runtime, rt.StringValue(s)), nil
	}
	if len(separator) == 0 {
		if len(s) == 0 {
			return c.PushingNext1(t.Runtime, rt.StringValue("")), nil
		}
		if len(s) > math.MaxInt/n {
			return nil, errRepTooLarge
		}
		totalBytes := n * len(s)
		t.RequireBytes(totalBytes)
		t.RequireCPU(uint64(totalBytes/16 + 1))
		return c.PushingNext1(t.Runtime, rt.StringValue(strings.Repeat(s, n))), nil
	}
	if (len(s) > 0 && len(s) > math.MaxInt/n) || len(separator) > math.MaxInt/(n-1) {
		return nil, errRepTooLarge
	}
	strBytes := n * len(s)
	sepBytes := (n - 1) * len(separator)
	if strBytes > math.MaxInt-sepBytes {
		return nil, errRepTooLarge
	}
	totalBytes := strBytes + sepBytes
	t.RequireBytes(totalBytes)
	t.RequireCPU(uint64(totalBytes/16 + 1))
	var builder strings.Builder
	builder.Grow(totalBytes)
	builder.WriteString(s)
	builder.WriteString(separator)
	builder.WriteString(s)
	for builder.Len() < totalBytes {
		chunk := builder.String()[len(s):]
		remaining := totalBytes - builder.Len()
		if len(chunk) > remaining {
			chunk = chunk[:remaining]
		}
		builder.WriteString(chunk)
	}
	return c.PushingNext1(t.Runtime, rt.StringValue(builder.String())), nil
}

func reverse(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	s, err := c.StringArg(0)
	if err != nil {
		return nil, err
	}
	t.RequireCPU(uint64(len(s)/16 + 1))
	if len(s) <= 1 {
		if c.Arg(0).Type() == rt.StringType {
			return c.PushingNext1(t.Runtime, c.Arg(0)), nil
		}
		t.RequireBytes(len(s))
		return c.PushingNext1(t.Runtime, rt.StringValue(s)), nil
	}
	t.RequireBytes(len(s))
	var builder strings.Builder
	builder.Grow(len(s))
	for i := len(s) - 1; i >= 0; i-- {
		builder.WriteByte(s[i])
	}
	return c.PushingNext1(t.Runtime, rt.StringValue(builder.String())), nil
}

func sub(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.CheckNArgs(2); err != nil {
		return nil, err
	}
	s, err := c.StringArg(0)
	if err != nil {
		return nil, err
	}
	ii, err := intArg(t, c, 1)
	if err != nil {
		return nil, err
	}
	i := luastrings.StringNormPos(s, rt.ClampToInt(ii))
	j := len(s)
	if c.NArgs() >= 3 && !c.Arg(2).IsNil() {
		jj, err := intArg(t, c, 2)
		if err != nil {
			return nil, err
		}
		j = luastrings.StringNormPos(s, rt.ClampToInt(jj))
	}
	var slice string
	i = maxpos(1, i)
	j = minpos(len(s), j)
	if i <= len(s) && i <= j {
		length := j - i + 1
		t.RequireCPU(uint64(length/16 + 1))
		t.RequireBytes(length)
		slice = s[i-1 : j]
	}
	return c.PushingNext1(t.Runtime, rt.StringValue(slice)), nil
}
