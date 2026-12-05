package base

import (
	"errors"

	rt "github.com/cafecito-games/luascript/internal/runtime"
)

// Load installs the pure, deterministic subset of Lua's base library into env.
func Load(r *rt.Runtime, env *rt.Table) {
	r.SetEnv(env, "_G", rt.TableValue(env))
	r.SetEnv(env, "_VERSION", rt.StringValue("Lua 5.5"))
	r.SetEnv(env, "next", rt.FunctionValue(nextGoFunc))

	rt.SolemnlyDeclareCompliance(
		rt.ComplyCpuSafe|rt.ComplyMemSafe|rt.ComplyTimeSafe|rt.ComplyIoSafe,

		r.SetEnvGoFunc(env, "assert", assert, 1, true, rt.NoYieldAcross),
		r.SetEnvGoFunc(env, "error", errorF, 2, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(env, "getmetatable", getmetatable, 1, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(env, "ipairs", ipairs, 1, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(env, "pairs", pairs, 1, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(env, "pcall", pcall, 1, true),
		r.SetEnvGoFunc(env, "rawequal", rawequal, 2, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(env, "rawget", rawget, 2, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(env, "rawlen", rawlen, 1, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(env, "rawset", rawset, 3, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(env, "select", selectF, 1, true, rt.NoYieldAcross),
		r.SetEnvGoFunc(env, "setmetatable", setmetatable, 2, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(env, "tonumber", tonumber, 2, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(env, "tostring", tostring, 1, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(env, "type", typeString, 1, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(env, "xpcall", xpcall, 2, true),
	)
}

func tostring(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	s, err := ToString(t, c.Arg(0))
	if err != nil {
		return nil, err
	}
	return c.PushingNext1(t.Runtime, rt.StringValue(s)), nil
}

var (
	tostringMetaName = rt.StringValue("__tostring")
	nameMetaName     = rt.StringValue("__name")
)

func chargeStringConversionCPU(t *rt.Thread, value rt.Value) {
	if s, ok := value.TryString(); ok {
		t.RequireCPU(uint64(len(s)/64 + 1))
	}
}

func intArg(t *rt.Thread, c *rt.GoCont, index int) (int64, error) {
	chargeStringConversionCPU(t, c.Arg(index))
	return c.IntArg(index)
}

// ToString converts a Lua value to a string, invoking __tostring if present.
func ToString(t *rt.Thread, v rt.Value) (string, error) {
	if meta := t.RawMetatable(v); meta != nil {
		if f := rt.RawGet(meta, tostringMetaName); !f.IsNil() {
			term := rt.NewTerminationWith(t.CurrentCont(), 1, false)
			if err := rt.Call(t, f, []rt.Value{v}, term); err != nil {
				return "", err
			}
			res := term.Get(0)
			s, ok := res.ToString()
			if !ok {
				return "", errors.New("'__tostring' must return a string")
			}
			if res.Type() != rt.StringType {
				t.RequireBytes(len(s))
			}
			return s, nil
		}
		if v.Type() == rt.TableType || v.Type() == rt.UserDataType {
			if nameStr, ok := rt.RawGet(meta, nameMetaName).TryString(); ok {
				t.RequireCPU(uint64(len(nameStr)/64 + 1))
				// Output is "%s: 0x%x" (len(nameStr)+5 to len(nameStr)+20 bytes).
				// Pre-charge the tight lower bound before v.ToString() so huge
				// __name values fail without allocating while valid results that
				// fit in the remaining quota are never rejected by over-reservation,
				// then charge the remaining hex-ID suffix bytes (at most 15 bytes).
				minBytes := len(nameStr) + 5
				t.RequireBytes(minBytes)
				s, _ := v.ToString()
				if len(s) > minBytes {
					t.RequireBytes(len(s) - minBytes)
				}
				return s, nil
			}
		}
	}
	s, _ := v.ToString()
	t.RequireBytes(len(s))
	return s, nil
}
