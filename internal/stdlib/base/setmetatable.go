package base

import (
	"errors"

	rt "github.com/cafecito-games/luascript/internal/runtime"
)

func setmetatable(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.CheckNArgs(2); err != nil {
		return nil, err
	}
	tbl, err := c.TableArg(0)
	if err != nil {
		return nil, err
	}
	if tbl.IsFrozen() {
		return nil, errors.New("attempt to modify a read-only table")
	}
	if !rt.RawGet(tbl.Metatable(), rt.StringValue("__metatable")).IsNil() {
		return nil, errors.New("cannot set metatable")
	}
	if c.Arg(1).IsNil() {
		tbl.SetMetatable(nil)
	} else if meta, err := c.TableArg(1); err == nil {
		if err := t.SetRawMetatable(c.Arg(0), meta); err != nil {
			return nil, err
		}
	} else {
		return nil, err
	}
	return c.PushingNext1(t.Runtime, c.Arg(0)), nil
}
