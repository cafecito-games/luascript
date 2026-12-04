package utf8lib

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	rt "github.com/cafecito-games/luascript/internal/runtime"
)

func TestUTF8CharReleasesMemoryOnError(t *testing.T) {
	r := rt.New(nil)
	r.PushContext(rt.RuntimeContextDef{
		HardLimits: rt.RuntimeResources{
			Cpu:    100_000,
			Memory: 256 * 1024,
		},
	})
	defer r.PopContext()

	args := make([]rt.Value, 1000)
	for i := range args {
		args[i] = rt.IntValue(65)
	}

	charFunc := rt.NewGoFunction(char, "char", 0, true, rt.NoYieldAcross)

	// Failing with a non-integer argument must release the entire maxLen reservation.
	args[len(args)-1] = rt.StringValue("bad")
	cont := rt.NewGoCont(r.MainThread(), charFunc, rt.NewTerminationWith(nil, 1, false))
	cont.PushEtc(r, args)
	before := r.UsedResources().Memory
	_, err := char(r.MainThread(), cont)
	require.Error(t, err)
	assert.Equal(t, before, r.UsedResources().Memory, "maxLen leaked on bad type error")

	// Failing with an out-of-range integer must also release the entire maxLen reservation.
	args[len(args)-1] = rt.IntValue(-1)
	cont = rt.NewGoCont(r.MainThread(), charFunc, rt.NewTerminationWith(nil, 1, false))
	cont.PushEtc(r, args)
	before = r.UsedResources().Memory
	_, err = char(r.MainThread(), cont)
	require.Error(t, err)
	assert.Equal(t, before, r.UsedResources().Memory, "maxLen leaked on out-of-range error")
}
