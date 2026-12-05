package base

import rt "github.com/cafecito-games/luascript/internal/runtime"

func assert(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	arg := c.Arg(0)
	etc := c.Etc()
	if !rt.Truth(arg) {
		if len(etc) == 0 {
			return nil, rt.NewError(rt.StringValue("assertion failed!")).AddContext(c.Next(), 1)
		}
		return nil, rt.NewError(etc[0]).AddContext(c.Next(), 0)
	}
	next := c.Next()
	if len(etc) > 0 {
		t.RequireCPU(uint64(len(etc)))
	}
	t.Push1(next, arg)
	t.Push(next, etc...)
	return next, nil
}
