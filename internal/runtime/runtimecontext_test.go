package runtime

import (
	"io"
	"testing"
	"unsafe"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/internal/code"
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

func TestPopContextUsageMatchesPopContextAndZeroAllocs(t *testing.T) {
	runtimeInstance := New(io.Discard)
	mainThread := runtimeInstance.MainThread()

	definition := RuntimeContextDef{
		HardLimits: RuntimeResources{Cpu: 1000, Memory: 4096},
	}

	ctx, err := mainThread.CallContext(definition, func() error {
		runtimeInstance.RequireCPU(42)
		runtimeInstance.RequireMem(128)
		return nil
	})
	require.NoError(t, err)

	used, err := mainThread.CallContextUsage(definition, func() error {
		runtimeInstance.RequireCPU(42)
		runtimeInstance.RequireMem(128)
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, ctx.TotalUsedResources(), used)

	// Verify killed context clamping matches PopContext.
	tightDefinition := RuntimeContextDef{
		HardLimits: RuntimeResources{Cpu: 10, Memory: 4096},
	}
	killedCtx, killedErr := mainThread.CallContext(tightDefinition, func() error {
		runtimeInstance.RequireCPU(25)
		return nil
	})
	require.Error(t, killedErr)
	killedUsed, killedUsageErr := mainThread.CallContextUsage(tightDefinition, func() error {
		runtimeInstance.RequireCPU(25)
		return nil
	})
	require.Error(t, killedUsageErr)
	assert.Equal(t, killedCtx.TotalUsedResources(), killedUsed)

	// Verify Parent() view detaches cleanly when PopContextUsage pops a viewed frame.
	var manager runtimeContextManager
	manager.PushContext(RuntimeContextDef{HardLimits: RuntimeResources{Cpu: 100}})
	manager.RequireCPU(15)
	manager.PushContext(RuntimeContextDef{HardLimits: RuntimeResources{Cpu: 50}})
	parentView := manager.Parent()
	require.NotNil(t, parentView)
	manager.RequireCPU(7)
	innerUsed, ok := manager.PopContextUsage()
	require.True(t, ok)
	assert.Equal(t, RuntimeResources{Cpu: 7}, innerUsed)
	assert.Equal(t, uint64(22), parentView.UsedResources().Cpu)
	outerUsed, ok := manager.PopContextUsage()
	require.True(t, ok)
	assert.Equal(t, RuntimeResources{Cpu: 22}, outerUsed)
	assert.Equal(t, StatusDone, parentView.Status())
	assert.Equal(t, uint64(22), parentView.TotalUsedResources().Cpu)

	// Verify zero allocations on the hot PopContextUsage path.
	fn := func() error {
		runtimeInstance.RequireCPU(5)
		return nil
	}
	allocs := testing.AllocsPerRun(50, func() {
		_, callErr := mainThread.CallContextUsage(definition, fn)
		if callErr != nil {
			t.Fatalf("unexpected error: %v", callErr)
		}
	})
	assert.Zero(t, allocs, "CallContextUsage should allocate 0 objects")
}

func TestCallRootContextUsageMatchesCallContextAndZeroAllocs(t *testing.T) {
	runtimeInstance := New(io.Discard)
	mainThread := runtimeInstance.MainThread()

	definition := RuntimeContextDef{
		HardLimits:    RuntimeResources{Cpu: 1000, Memory: 4096},
		RequiredFlags: ComplyCpuSafe | ComplyMemSafe,
	}

	genBefore := runtimeInstance.ResetGeneration()
	used, err := mainThread.CallRootContextUsage(definition, func() error {
		runtimeInstance.RequireCPU(42)
		runtimeInstance.RequireMem(128)
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, RuntimeResources{Cpu: 42, Memory: 128}, used)
	assert.Greater(t, runtimeInstance.ResetGeneration(), genBefore, "CallRootContextUsage must advance ResetGeneration")
	assert.Equal(t, StatusLive, runtimeInstance.Status())
	assert.Equal(t, RuntimeResources{}, runtimeInstance.HardLimits())

	// Verify killed context clamping matches CallContextUsage.
	tightDefinition := RuntimeContextDef{
		HardLimits:    RuntimeResources{Cpu: 10, Memory: 4096},
		RequiredFlags: ComplyCpuSafe | ComplyMemSafe,
	}
	killedUsed, killedErr := mainThread.CallRootContextUsage(tightDefinition, func() error {
		runtimeInstance.RequireCPU(25)
		return nil
	})
	require.Error(t, killedErr)
	assert.Equal(t, uint64(10), killedUsed.Cpu)
	assert.Equal(t, StatusLive, runtimeInstance.Status())
	assert.Equal(t, RuntimeResources{}, runtimeInstance.HardLimits())

	// Verify fallback when called inside an already-pushed nested context.
	runtimeInstance.PushContext(RuntimeContextDef{HardLimits: RuntimeResources{Cpu: 100}})
	nestedUsed, nestedErr := mainThread.CallRootContextUsage(RuntimeContextDef{HardLimits: RuntimeResources{Cpu: 50}}, func() error {
		runtimeInstance.RequireCPU(15)
		return nil
	})
	require.NoError(t, nestedErr)
	assert.Equal(t, uint64(15), nestedUsed.Cpu)
	outerUsed, ok := runtimeInstance.PopContextUsage()
	require.True(t, ok)
	assert.Equal(t, uint64(15), outerUsed.Cpu)

	// Verify zero allocations on the hot CallRootContextUsage path.
	fn := func() error {
		runtimeInstance.RequireCPU(5)
		return nil
	}
	allocs := testing.AllocsPerRun(50, func() {
		_, callErr := mainThread.CallRootContextUsage(definition, fn)
		if callErr != nil {
			t.Fatalf("unexpected error: %v", callErr)
		}
	})
	assert.Zero(t, allocs, "CallRootContextUsage should allocate 0 objects")
}

func TestClosurePoolReusesSlotsAndPreservesAccounting(t *testing.T) {
	runtimeInstance := New(io.Discard, WithClosurePool())
	code0 := &Code{code: []code.Opcode{code.Call(0)}, RegCount: 1, UpvalueCount: 0}
	code1 := &Code{code: []code.Opcode{code.Call(0)}, RegCount: 1, UpvalueCount: 1}
	code2 := &Code{code: []code.Opcode{code.Call(0)}, RegCount: 1, UpvalueCount: 2}
	code3 := &Code{code: []code.Opcode{code.Call(0)}, RegCount: 1, UpvalueCount: 3}

	// Warm up chunk 0.
	closure0 := NewClosure(runtimeInstance, code0)
	assert.Empty(t, closure0.Upvalues)
	closure1 := NewClosure(runtimeInstance, code1)
	closure1.AddUpvalue(NewCell(IntValue(1)))
	closure2 := NewClosure(runtimeInstance, code2)
	closure2.AddUpvalue(NewCell(IntValue(2)))
	closure2.AddUpvalue(NewCell(IntValue(3)))
	assert.Equal(t, IntValue(1), closure1.GetUpvalue(0))
	assert.Equal(t, IntValue(3), closure2.GetUpvalue(1))
	runtimeInstance.ResetClosurePool()

	// Exact memory accounting must match Closure struct size + upvalue Cell sizes.
	used, err := runtimeInstance.MainThread().CallContextUsage(RuntimeContextDef{
		HardLimits: RuntimeResources{Memory: 4096},
	}, func() error {
		_ = NewClosure(runtimeInstance, code0)
		_ = NewClosure(runtimeInstance, code1)
		_ = NewClosure(runtimeInstance, code2)
		_ = NewClosure(runtimeInstance, code3)
		return nil
	})
	require.NoError(t, err)
	wantMemory := uint64(4)*uint64(unsafe.Sizeof(Closure{})) + uint64(6)*uint64(unsafe.Sizeof(Cell{}))
	assert.Equal(t, wantMemory, used.Memory)
	runtimeInstance.ResetClosurePool()

	// Overflowing beyond max pooled slots falls back to heap and drops extra chunks on reset.
	for range closurePoolChunkSize*closurePoolMaxChunks + 10 {
		closure := NewClosure(runtimeInstance, code1)
		assert.Len(t, closure.Upvalues, 1)
	}
	runtimeInstance.ResetClosurePool()
	assert.NotNil(t, runtimeInstance.closurePool.chunks[0])
	for index := 1; index < closurePoolMaxChunks; index++ {
		assert.Nil(t, runtimeInstance.closurePool.chunks[index])
	}

	// Zero allocations for up to 2 upvalues on pooled runtime.
	cell := NewCell(IntValue(7))
	allocs := testing.AllocsPerRun(50, func() {
		first := NewClosure(runtimeInstance, code0)
		second := NewClosure(runtimeInstance, code1)
		second.AddUpvalue(cell)
		third := NewClosure(runtimeInstance, code2)
		third.AddUpvalue(cell)
		third.AddUpvalue(cell)
		_ = first
		runtimeInstance.ResetClosurePool()
	})
	assert.Zero(t, allocs, "pooled NewClosure with <=2 upvalues should allocate 0 objects")
}

func TestTableTemplateDirtyTrackingAndRestore(t *testing.T) {
	runtimeInstance := New(io.Discard)
	base := runtimeInstance.NewTableWithCapacity(0, 4)
	runtimeInstance.SetTable(base, StringValue("alpha"), IntValue(1))
	runtimeInstance.SetTable(base, StringValue("beta"), IntValue(2))
	runtimeInstance.SetTable(base, StringValue("_G"), TableValue(base))
	template := NewTableTemplate(base, StringValue("_G"))
	assert.Equal(t, 4, template.HashSlotCount())

	reused := runtimeInstance.PrepareReusedFromTemplate(nil, template)
	assert.False(t, reused.IsDirty())
	assert.Equal(t, TableValue(reused), reused.Get(StringValue("_G")))
	assert.Equal(t, IntValue(1), reused.Get(StringValue("alpha")))
	firstID := reused.objectID()

	// Read-only reuse assigns a new ID and keeps dirty == false.
	reused2 := runtimeInstance.PrepareReusedFromTemplate(reused, template)
	assert.Same(t, reused, reused2)
	assert.NotEqual(t, firstID, reused2.objectID())
	assert.False(t, reused2.IsDirty())

	// Mutation via setIndexStringAt marks dirty and RestoreFromTemplate restores cleanly.
	var hint lookupHint
	require.NoError(t, setIndexStringAt(runtimeInstance.MainThread(), TableValue(reused2), StringValue("alpha"), NilValue, &hint))
	assert.True(t, reused2.IsDirty())
	assert.True(t, reused2.Get(StringValue("alpha")).IsNil())

	reused3 := runtimeInstance.PrepareReusedFromTemplate(reused2, template)
	assert.Same(t, reused2, reused3)
	assert.False(t, reused3.IsDirty())
	assert.Equal(t, IntValue(1), reused3.Get(StringValue("alpha")))
	assert.Equal(t, TableValue(reused3), reused3.Get(StringValue("_G")))
}
