package stringlib

import (
	"errors"
	"fmt"
	"strings"

	"github.com/cafecito-games/luascript/internal/luastrings"
	rt "github.com/cafecito-games/luascript/internal/runtime"
)

// Load creates and returns the frozen Lua string standard library and registers
// a frozen string metatable on r.
func Load(r *rt.Runtime) *rt.Table {
	pkg := rt.NewTable()
	pkgVal := rt.TableValue(pkg)

	rt.SolemnlyDeclareCompliance(
		rt.ComplyCpuSafe|rt.ComplyMemSafe|rt.ComplyTimeSafe|rt.ComplyIoSafe,

		r.SetEnvGoFunc(pkg, "byte", bytef, 3, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "char", char, 0, true, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "find", find, 4, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "gmatch", gmatch, 3, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "gsub", gsub, 4, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "len", lenf, 1, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "lower", lower, 1, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "match", match, 3, false, rt.NoYieldAcross),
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
	if c.NArgs() >= 2 {
		ii, err := c.IntArg(1)
		if err != nil {
			return nil, err
		}
		i = luastrings.StringNormPos(s, rt.ClampToInt(ii))
		j = i
	}
	if c.NArgs() >= 3 {
		jj, err := c.IntArg(2)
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
		x, ok := rt.ToInt(v)
		if !ok {
			return nil, errors.New("arguments must be integers")
		}
		if x < 0 || x > 255 {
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
	t.RequireBytes(len(s))
	s = strings.ToLower(s)
	return c.PushingNext1(t.Runtime, rt.StringValue(s)), nil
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
	t.RequireBytes(len(s))
	s = strings.ToUpper(s)
	return c.PushingNext1(t.Runtime, rt.StringValue(s)), nil
}

func rep(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.CheckNArgs(2); err != nil {
		return nil, err
	}
	ls, err := c.StringArg(0)
	if err != nil {
		return nil, err
	}
	ln, err := c.IntArg(1)
	if err != nil {
		return nil, err
	}
	n := rt.ClampToInt(ln)
	if n < 0 {
		return nil, errors.New("#2 out of range")
	}
	var sep []byte
	if c.NArgs() >= 3 {
		lsep, err := c.StringArg(2)
		if err != nil {
			return nil, err
		}
		sep = []byte(lsep)
	}
	if n == 0 {
		return c.PushingNext1(t.Runtime, rt.StringValue("")), nil
	}
	if n == 1 {
		return c.PushingNext1(t.Runtime, rt.StringValue(ls)), nil
	}
	if sep == nil {
		if len(ls) > 0 && (len(ls)*n/n != len(ls) || len(ls)*n < 0) {
			return nil, errors.New("rep causes overflow")
		}
		totalBytes := n * len(ls)
		t.RequireBytes(totalBytes)
		t.RequireCPU(uint64(totalBytes/16 + 1))
		return c.PushingNext1(t.Runtime, rt.StringValue(strings.Repeat(ls, n))), nil
	}
	s := []byte(ls)
	builder := strings.Builder{}
	sz1 := n * len(s)
	sz2 := (n - 1) * len(sep)
	sz := sz1 + sz2
	if (len(s) > 0 && sz1/n != len(s)) || (len(sep) > 0 && sz2/(n-1) != len(sep)) || sz < 0 {
		return nil, errors.New("rep causes overflow")
	}
	if sz == 0 {
		return c.PushingNext1(t.Runtime, rt.StringValue("")), nil
	}
	t.RequireBytes(sz)
	t.RequireCPU(uint64(sz/16 + 1))
	builder.Grow(sz)
	builder.Write(s)
	for {
		n--
		if n == 0 {
			break
		}
		builder.Write(sep)
		builder.Write(s)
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
	t.RequireBytes(len(s))
	sb := []byte(s)
	l := len(s) - 1
	for i := 0; 2*i <= l; i++ {
		sb[i], sb[l-i] = sb[l-i], sb[i]
	}
	return c.PushingNext1(t.Runtime, rt.StringValue(string(sb))), nil
}

func sub(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.CheckNArgs(2); err != nil {
		return nil, err
	}
	s, err := c.StringArg(0)
	if err != nil {
		return nil, err
	}
	ii, err := c.IntArg(1)
	if err != nil {
		return nil, err
	}
	i := luastrings.StringNormPos(s, rt.ClampToInt(ii))
	j := len(s)
	if c.NArgs() >= 3 {
		jj, err := c.IntArg(2)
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
