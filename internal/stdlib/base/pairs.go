package base

import (
	"unsafe"

	rt "github.com/cafecito-games/luascript/internal/runtime"
)

func pairsNormalizer(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	// NewGoCont charges 4 Value slots while GoCont.RunInThread only releases
	// c.NArgs() slots; release the unused slots so memory accounting stays balanced.
	if unused := 4 - c.NArgs(); unused > 0 {
		t.ReleaseArrSize(unsafe.Sizeof(rt.Value{}), unused)
	}
	next := c.Next()
	var results [4]rt.Value
	for index := 0; index < 4 && index < c.NArgs(); index++ {
		results[index] = c.Arg(index)
	}
	t.Push(next, results[0], results[1], results[2], results[3])
	return next, nil
}

var pairsNormalizerGoFunc = rt.NewGoFunction(pairsNormalizer, "pairs", 4, false, rt.NoYieldAcross)

func pairs(t *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
	if err := c.Check1Arg(); err != nil {
		return nil, err
	}
	collection := c.Arg(0)
	next := c.Next()
	if pairsMeta := rt.RawGet(t.RawMetatable(collection), pairsMetaName); !pairsMeta.IsNil() {
		resultCont := next
		allocatedNormalizer := false
		if existing, ok := next.(*rt.GoCont); !ok || existing.GoFunction != pairsNormalizerGoFunc {
			resultCont = rt.NewGoCont(t, pairsNormalizerGoFunc, next)
			allocatedNormalizer = true
		}
		metaCont, err := rt.Continue(t, pairsMeta, resultCont)
		if err != nil {
			if allocatedNormalizer {
				t.ReleaseArrSize(unsafe.Sizeof(rt.Value{}), 4)
				t.ReleaseSize(unsafe.Sizeof(rt.GoCont{}))
			}
			return nil, err
		}
		t.Push1(metaCont, collection)
		return metaCont, nil
	}
	t.Push(next, rt.FunctionValue(nextGoFunc), collection, rt.NilValue, rt.NilValue)
	return next, nil
}

var pairsMetaName = rt.StringValue("__pairs")
