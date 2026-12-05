package base

import (
	"errors"

	rt "github.com/cafecito-games/luascript/internal/runtime"
)

func selectF(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	if s, ok := c.Arg(0).TryString(); ok {
		if len(s) > 0 && s[0] == '#' {
			return c.PushingNext1(t.Runtime, rt.IntValue(int64(len(c.Etc())))), nil
		}
		chargeStringConversionCPU(t, c.Arg(0))
	}
	n, err := c.IntArg(0)
	if err != nil {
		return nil, errors.New("#1 must be an integer or '#'")
	}
	etc := c.Etc()
	if n < 0 {
		n += int64(len(etc)) + 1
	}
	if n < 1 {
		return nil, errors.New("#1 out of range")
	}
	next := c.Next()
	if n <= int64(len(etc)) {
		forwarded := etc[n-1:]
		t.RequireCPU(uint64(len(forwarded)))
		t.Push(next, forwarded...)
	}
	return next, nil
}
