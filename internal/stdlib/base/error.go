package base

import (
	rt "github.com/cafecito-games/luascript/internal/runtime"
)

func errorF(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	var (
		level       int64 = 1
		errorObject rt.Value
	)
	if c.NArgs() > 0 {
		errorObject = c.Arg(0)
	}
	if c.NArgs() >= 2 && !c.Arg(1).IsNil() {
		var argErr error
		level, argErr = intArg(t, c, 1)
		if argErr != nil {
			return nil, argErr
		}
	}
	err := rt.NewError(errorObject)
	switch {
	case level <= 0:
		err = err.AddContext(c.Next(), 0)
	case level != 1:
		err = err.AddContext(c.Next(), rt.ClampToInt(level))
	}
	return nil, err
}
