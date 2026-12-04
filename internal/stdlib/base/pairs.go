package base

import rt "github.com/cafecito-games/luascript/internal/runtime"

var (
	pairsMetaName  = rt.StringValue("__pairs")
	pairsDebugInfo = rt.DebugInfo{
		Source: "[Go]",
		Name:   "pairs",
	}
)

// pairsTerminationParent marks the 4-slot Termination created by pairs so tail
// delegations to pairs reuse it without adding a Go frame or charging extra
// continuation memory, while preserving xpcall message handlers and tracebacks.
type pairsTerminationParent struct {
	cont rt.Cont
}

var _ rt.Cont = pairsTerminationParent{}

func (p pairsTerminationParent) Push(*rt.Runtime, rt.Value) {}

func (p pairsTerminationParent) PushEtc(*rt.Runtime, []rt.Value) {}

func (p pairsTerminationParent) RunInThread(*rt.Thread) (rt.Cont, error) {
	return nil, nil
}

func (p pairsTerminationParent) Next() rt.Cont {
	return p.cont.Next()
}

func (p pairsTerminationParent) Parent() rt.Cont {
	return p.cont.Parent()
}

func (p pairsTerminationParent) DebugInfo() *rt.DebugInfo {
	return &pairsDebugInfo
}

func pairs(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	collection := c.Arg(0)
	next := c.Next()
	if pairsMeta := rt.RawGet(t.RawMetatable(collection), pairsMetaName); !pairsMeta.IsNil() {
		if term, ok := next.(*rt.Termination); ok && term.DebugInfo() == &pairsDebugInfo {
			metaCont, err := rt.Continue(t, pairsMeta, next)
			if err != nil {
				return nil, err
			}
			t.Push1(metaCont, collection)
			return metaCont, nil
		}
		var results [4]rt.Value
		termination := rt.NewTermination(pairsTerminationParent{cont: c}, results[:], nil)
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
