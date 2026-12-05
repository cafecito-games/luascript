package runtime

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRuntimeResourcesDominates(t *testing.T) {
	assert.True(t, (RuntimeResources{}).Dominates(RuntimeResources{Cpu: 10, Memory: 20}))
	assert.True(t, (RuntimeResources{Cpu: 10, Memory: 20}).Dominates(RuntimeResources{Cpu: 5, Memory: 10}))
	assert.False(t, (RuntimeResources{Cpu: 10}).Dominates(RuntimeResources{Cpu: 10}))
	assert.False(t, (RuntimeResources{Memory: 10}).Dominates(RuntimeResources{Memory: 11}))
}

func TestRuntimeResourcesRemoveAndMerge(t *testing.T) {
	removed := (RuntimeResources{Cpu: 10, Memory: 5}).Remove(RuntimeResources{Cpu: 4, Memory: 10})
	assert.Equal(t, RuntimeResources{Cpu: 6, Memory: 0}, removed)

	merged := (RuntimeResources{Cpu: 10, Memory: 0}).Merge(RuntimeResources{Cpu: 20, Memory: 50})
	assert.Equal(t, RuntimeResources{Cpu: 10, Memory: 50}, merged)
}

func TestContextManagerNoUnderflowAndClampsRelease(t *testing.T) {
	var manager runtimeContextManager
	manager.ResetRoot(RuntimeResources{Cpu: 100, Memory: 0}, 0)

	assert.Equal(t, uint64(100), manager.UnusedCPU())
	assert.Equal(t, uint64(0), manager.UnusedMem())

	manager.RequireCPU(40)
	assert.Equal(t, uint64(60), manager.UnusedCPU())
	assert.Equal(t, uint64(0), manager.UnusedMem())

	manager.ResetRoot(RuntimeResources{Cpu: 0, Memory: 100}, 0)
	manager.RequireMem(30)
	assert.Equal(t, uint64(70), manager.UnusedMem())
	assert.Equal(t, uint64(0), manager.UnusedCPU())

	// Releasing more than currently tracked clamps cleanly to zero without panicking.
	manager.ReleaseMem(500)
	assert.Equal(t, uint64(0), manager.UsedResources().Memory)
}

func TestFrozenTableRejectsAllMutationPaths(t *testing.T) {
	r := New(nil)
	tbl := r.NewTable()
	r.SetTable(tbl, StringValue("name"), StringValue("goblin"))
	r.SetTable(tbl, IntValue(1), IntValue(42))
	tbl.Freeze()

	assert.True(t, tbl.IsFrozen())
	require.ErrorIs(t, r.SetTableCheck(tbl, StringValue("name"), StringValue("orc")), errTableIsReadOnly)
	require.ErrorIs(t, SetIndex(r.MainThread(), TableValue(tbl), StringValue("name"), StringValue("orc")), errTableIsReadOnly)
	require.ErrorIs(t, SetIndex(r.MainThread(), TableValue(tbl), IntValue(1), IntValue(99)), errTableIsReadOnly)
	require.ErrorIs(t, SetIndexString(r.MainThread(), TableValue(tbl), StringValue("name"), StringValue("orc")), errTableIsReadOnly)
	require.ErrorIs(t, setIndexStringAt(r.MainThread(), TableValue(tbl), StringValue("name"), StringValue("orc"), &lookupHint{}), errTableIsReadOnly)
	require.ErrorIs(t, r.SetRawMetatable(TableValue(tbl), r.NewTable()), errTableIsReadOnly)

	// Verify reads still return the original values.
	assert.Equal(t, StringValue("goblin"), tbl.Get(StringValue("name")))
	assert.Equal(t, IntValue(42), tbl.Get(IntValue(1)))
}

func TestDeterministicObjectIDsAndToString(t *testing.T) {
	runOnce := func() (string, string) {
		r := New(nil)
		tbl := r.NewTable()
		fn := r.NewGoFunction(func(_ *Thread, c *GoCont) (Cont, error) {
			return c.Next(), nil
		}, "noop", 0, false)
		ts, _ := TableValue(tbl).ToString()
		fs, _ := FunctionValue(fn).ToString()
		return ts, fs
	}

	t1, f1 := runOnce()
	t2, f2 := runOnce()
	assert.Equal(t, t1, t2)
	assert.Equal(t, f1, f2)
	assert.Contains(t, t1, "table: 0x")
}

func TestHardStopTerminatesRunLoopAtFlushPoint(t *testing.T) {
	r := New(nil)
	mt := r.MainThread()
	clos, err := r.CompileAndLoadLuaChunk("hard_stop", []byte(`
		local s = 0
		for i = 1, 10000 do
			s = s + i
		end
		return s
	`), TableValue(r.GlobalEnv()))
	require.NoError(t, err)

	ctx, callErr := mt.CallContext(RuntimeContextDef{
		HardLimits: RuntimeResources{Cpu: 1_000_000},
	}, func() error {
		r.SetStopLevel(HardStop)
		term := NewTerminationWith(nil, 1, false)
		return Call(mt, FunctionValue(clos), nil, term)
	})
	require.Error(t, callErr)
	assert.Equal(t, StatusKilled, ctx.Status())
}

func TestAllocatedMemUnchangedByKilledChildPop(t *testing.T) {
	var manager runtimeContextManager
	manager.PushContext(RuntimeContextDef{
		HardLimits: RuntimeResources{Memory: 100},
	})
	manager.RequireMem(10)
	assert.Equal(t, uint64(10), manager.AllocatedMem())

	manager.PushContext(RuntimeContextDef{})
	manager.RequireMem(20)
	parent := manager.Parent()
	require.NotNil(t, parent)
	func() {
		defer func() {
			require.NotNil(t, recover())
		}()
		parent.SetStopLevel(HardStop)
	}()

	popped := manager.PopContext()
	require.NotNil(t, popped)
	assert.Equal(t, uint64(30), manager.UsedResources().Memory)
	assert.Equal(t, uint64(10), manager.AllocatedMem())

	manager.ReleaseMem(20)
	assert.Equal(t, uint64(10), manager.UsedResources().Memory)
	assert.Equal(t, uint64(10), manager.AllocatedMem())

	manager.ReleaseMem(5)
	assert.Equal(t, uint64(5), manager.UsedResources().Memory)
	assert.Equal(t, uint64(10), manager.AllocatedMem())
}
