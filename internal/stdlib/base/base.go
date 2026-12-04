package base

import (
	"errors"

	rt "github.com/cafecito-games/luascript/internal/runtime"
)

// Load installs the pure, deterministic subset of Lua's base library into env.
func Load(r *rt.Runtime, env *rt.Table) {
	r.SetEnv(env, "_G", rt.TableValue(env))
	r.SetEnv(env, "_VERSION", rt.StringValue("Lua 5.5"))

	rt.SolemnlyDeclareCompliance(
		rt.ComplyCpuSafe|rt.ComplyMemSafe|rt.ComplyTimeSafe|rt.ComplyIoSafe,

		r.SetEnvGoFunc(env, "assert", assert, 1, true, rt.NoYieldAcross),
		r.SetEnvGoFunc(env, "error", errorF, 2, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(env, "getmetatable", getmetatable, 1, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(env, "ipairs", ipairs, 1, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(env, "next", next, 2, false, rt.NoYieldAcross),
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

// ToString converts a Lua value to a string, invoking __tostring if present.
func ToString(t *rt.Thread, v rt.Value) (string, error) {
	term := rt.NewTerminationWith(t.CurrentCont(), 1, false)
	err, ok := rt.Metacall(t, v, "__tostring", []rt.Value{v}, term)
	if ok {
		if err != nil {
			return "", err
		}
		res := term.Get(0)
		s, ok := res.TryString()
		if !ok {
			return "", errors.New("'__tostring' must return a string")
		}
		return s, nil
	}
	s, _ := v.ToString()
	t.RequireBytes(len(s))
	return s, nil
}
