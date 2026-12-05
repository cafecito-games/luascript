package coroutinelib

import (
	rt "github.com/cafecito-games/luascript/internal/runtime"
)

const complianceFlags = rt.ComplyCpuSafe | rt.ComplyMemSafe | rt.ComplyTimeSafe | rt.ComplyIoSafe

// Load creates and returns the frozen, deterministic Lua 5.5 coroutine standard library.
func Load(r *rt.Runtime) *rt.Table {
	pkg := rt.NewTable()

	rt.SolemnlyDeclareCompliance(
		complianceFlags,

		r.SetEnvGoFunc(pkg, "close", closeCoroutine, 1, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "create", create, 1, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "isyieldable", isYieldable, 1, false),
		r.SetEnvGoFunc(pkg, "resume", resume, 1, true),
		r.SetEnvGoFunc(pkg, "running", running, 0, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "status", status, 1, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "wrap", wrap, 1, false, rt.NoYieldAcross),
		r.SetEnvGoFunc(pkg, "yield", yield, 0, true),
	)

	pkg.Freeze()
	return pkg
}

func create(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	fn, err := c.CallableArg(0)
	if err != nil {
		return nil, err
	}
	co, err := rt.NewCoroutine(t, fn)
	if err != nil {
		return nil, err
	}
	return c.PushingNext1(t.Runtime, rt.ThreadValue(co)), nil
}

func resume(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	co, err := c.ThreadArg(0)
	if err != nil {
		return nil, err
	}
	return rt.ResumeCoroutine(t, co, c.Etc(), c.Next(), false)
}

func yield(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	return rt.YieldCoroutine(t, c, c.Etc())
}

func status(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	co, err := c.ThreadArg(0)
	if err != nil {
		return nil, err
	}
	var label string
	if co == t {
		label = "running"
	} else {
		switch co.Status() {
		case rt.ThreadOK:
			label = "running"
		case rt.ThreadSuspended:
			label = "suspended"
		case rt.ThreadNormal:
			label = "normal"
		default:
			label = "dead"
		}
	}
	return c.PushingNext1(t.Runtime, rt.StringValue(label)), nil
}

func isYieldable(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	target := t
	if c.NArgs() > 0 && !c.Arg(0).IsNil() {
		co, err := c.ThreadArg(0)
		if err != nil {
			return nil, err
		}
		target = co
	}
	return c.PushingNext1(t.Runtime, rt.BoolValue(target.IsYieldable())), nil
}

func running(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	return c.PushingNext(t.Runtime, rt.ThreadValue(t), rt.BoolValue(t.IsMain())), nil
}

func wrap(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	fn, err := c.CallableArg(0)
	if err != nil {
		return nil, err
	}
	co, err := rt.NewCoroutine(t, fn)
	if err != nil {
		return nil, err
	}
	wrapper := t.NewGoFunction(func(caller *rt.Thread, callCont *rt.GoCont) (rt.Cont, error) {
		return rt.ResumeCoroutine(caller, co, callCont.Etc(), callCont.Next(), true)
	}, "coroutine.wrap", 0, true)
	wrapper.SolemnlyDeclareCompliance(complianceFlags)
	return c.PushingNext1(t.Runtime, rt.FunctionValue(wrapper)), nil
}

func closeCoroutine(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	co, err := c.ThreadArg(0)
	if err != nil {
		return nil, err
	}
	ok, errVal, callErr := rt.CloseCoroutine(t, co)
	if callErr != nil {
		return nil, callErr
	}
	if ok {
		return c.PushingNext1(t.Runtime, rt.BoolValue(true)), nil
	}
	return c.PushingNext(t.Runtime, rt.BoolValue(false), errVal), nil
}
