package base

import rt "github.com/cafecito-games/luascript/internal/runtime"

func pairs(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	collection := c.Arg(0)
	next := c.Next()
	if pairsMeta := rt.RawGet(t.RawMetatable(collection), pairsMetaName); !pairsMeta.IsNil() {
		var results [4]rt.Value
		termination := rt.NewTermination(c, results[:], nil)
		metaCont, err := rt.Continue(t, pairsMeta, termination)
		if err != nil {
			return nil, err
		}
		t.Push1(metaCont, collection)
		if err := t.RunContinuation(metaCont); err != nil {
			return nil, err
		}
		t.Push(next, termination.Get(0), termination.Get(1), termination.Get(2), termination.Get(3))
		return next, nil
	}
	t.Push(next, rt.FunctionValue(nextGoFunc), collection, rt.NilValue, rt.NilValue)
	return next, nil
}

var pairsMetaName = rt.StringValue("__pairs")
