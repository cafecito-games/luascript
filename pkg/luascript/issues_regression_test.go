package luascript_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

func TestLooseDecodeDenseArrayIsList(t *testing.T) {
	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	chunk, err := luascript.Compile("array.lua", []byte(`return {10, 20, 30}`), luascript.CompileOptions{})
	require.NoError(t, err)

	result, err := instance.Eval(chunk, luascript.CallOptions{})
	require.NoError(t, err)

	first := result.First()
	assert.Equal(t, luascript.KindList, first.Kind())
	items, ok := first.AsList()
	require.True(t, ok)
	assert.Equal(t, []luascript.Value{luascript.Int(10), luascript.Int(20), luascript.Int(30)}, items)

	// Host callback argument decoding also decodes dense arrays as KindList.
	var receivedKind luascript.ValueKind
	var receivedItems []luascript.Value
	callChunk, err := luascript.Compile("host_array.lua", []byte(`return function(f) f({10, 20, 30}) end`), luascript.CompileOptions{})
	require.NoError(t, err)
	_, err = instance.Call(callChunk, luascript.CallOptions{}, luascript.Func("f", func(call *luascript.HostCall) ([]luascript.Value, error) {
		receivedKind = call.Arg(0).Kind()
		receivedItems, _ = call.Arg(0).AsList()
		return nil, nil
	}))
	require.NoError(t, err)
	assert.Equal(t, luascript.KindList, receivedKind)
	assert.Equal(t, []luascript.Value{luascript.Int(10), luascript.Int(20), luascript.Int(30)}, receivedItems)

	// Empty table remains KindTable; sparse integer keys decode as KindTable.
	sparseChunk, err := luascript.Compile("sparse.lua", []byte(`return {}, {[1] = "a", [3] = "c"}`), luascript.CompileOptions{})
	require.NoError(t, err)
	sparseResult, err := instance.Eval(sparseChunk, luascript.CallOptions{})
	require.NoError(t, err)
	require.Len(t, sparseResult.Values, 2)
	assert.Equal(t, luascript.KindTable, sparseResult.Values[0].Kind())
	assert.Equal(t, luascript.KindTable, sparseResult.Values[1].Kind())
	sparseFields, ok := sparseResult.Values[1].AsTable()
	require.True(t, ok)
	assert.Equal(t, map[string]luascript.Value{"1": luascript.String("a"), "3": luascript.String("c")}, sparseFields)
}

func TestLooseDecodeIntAndStringKeyCollision(t *testing.T) {
	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	for _, testCase := range []struct {
		name   string
		source string
	}{
		{
			name:   "int and string key 1",
			source: `local t = {}; t[1] = "int"; t["1"] = "str"; return t`,
		},
		{
			name:   "string and int key 1",
			source: `local t = {}; t["1"] = "str"; t[1] = "int"; return t`,
		},
		{
			name:   "bool and string key true",
			source: `local t = {}; t[true] = 1; t["true"] = 2; return t`,
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			chunk, compileErr := luascript.Compile("collide.lua", []byte(testCase.source), luascript.CompileOptions{})
			require.NoError(t, compileErr)

			_, evalErr := instance.Eval(chunk, luascript.CallOptions{})
			require.ErrorIs(t, evalErr, luascript.ErrUnsupportedValue)
		})
	}
}

func TestFrozenTableFreezesNestedWritableTables(t *testing.T) {
	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	chunk, err := luascript.Compile("mutate_nested.lua", []byte(`return function(ctx) ctx.inner.hp = 999; return ctx.inner.hp end`), luascript.CompileOptions{})
	require.NoError(t, err)

	ctx := luascript.FrozenTable(map[string]luascript.Value{
		"inner": luascript.Table(map[string]luascript.Value{"hp": luascript.Int(10)}),
	})
	_, err = instance.Call(chunk, luascript.CallOptions{}, ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "read-only")

	// Non-frozen parent keeps nested writable table writable.
	mutableCtx := luascript.Table(map[string]luascript.Value{
		"inner": luascript.Table(map[string]luascript.Value{"hp": luascript.Int(10)}),
	})
	res, err := instance.Call(chunk, luascript.CallOptions{}, mutableCtx)
	require.NoError(t, err)
	hp, ok := res.First().AsInt()
	require.True(t, ok)
	assert.Equal(t, int64(999), hp)
}

func TestFrozenTableFreezesNestedWritableLists(t *testing.T) {
	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	listChunk, err := luascript.Compile("mutate_nested_list.lua", []byte(`return function(ctx) ctx[1][1] = 42 end`), luascript.CompileOptions{})
	require.NoError(t, err)

	frozenList := luascript.FrozenList([]luascript.Value{
		luascript.List([]luascript.Value{luascript.Int(1)}),
	})
	_, err = instance.Call(listChunk, luascript.CallOptions{}, frozenList)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "read-only")

	tableWithListChunk, err := luascript.Compile("mutate_table_list.lua", []byte(`return function(ctx) ctx.items[1] = 42 end`), luascript.CompileOptions{})
	require.NoError(t, err)

	frozenTable := luascript.FrozenTable(map[string]luascript.Value{
		"items": luascript.List([]luascript.Value{luascript.Int(1)}),
	})
	_, err = instance.Call(tableWithListChunk, luascript.CallOptions{}, frozenTable)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "read-only")
}

type customHostError struct {
	code int
}

func (hostErr *customHostError) Error() string {
	return fmt.Sprintf("host code %d", hostErr.code)
}

func TestHostErrorSentinelIdentityPreserved(t *testing.T) {
	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	chunk, err := luascript.Compile("call_host.lua", []byte(`return function(f) return f() end`), luascript.CompileOptions{})
	require.NoError(t, err)

	sentinel := errors.New("host boom")
	fn := luascript.Func("f", func(*luascript.HostCall) ([]luascript.Value, error) {
		return nil, sentinel
	})

	result, err := instance.Call(chunk, luascript.CallOptions{}, fn)
	require.Error(t, err)
	require.ErrorIs(t, err, sentinel)
	var runtimeErr *luascript.RuntimeError
	require.ErrorAs(t, err, &runtimeErr)
	assert.Contains(t, runtimeErr.Message, "host boom")
	require.Len(t, result.CallbackErrors, 1)
	require.ErrorIs(t, result.CallbackErrors[0], sentinel)

	typedErr := &customHostError{code: 503}
	typedFn := luascript.Func("g", func(*luascript.HostCall) ([]luascript.Value, error) {
		return nil, typedErr
	})
	_, err = instance.Call(chunk, luascript.CallOptions{}, typedFn)
	require.Error(t, err)
	var gotCustom *customHostError
	require.ErrorAs(t, err, &gotCustom)
	assert.Equal(t, 503, gotCustom.code)
}

func TestHostErrorCaughtByPcallIsReported(t *testing.T) {
	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	chunk, err := luascript.Compile("pcall_host.lua", []byte(`
		return function(f)
			local ok, errMsg = pcall(f)
			return ok, tostring(errMsg)
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	sentinel := errors.New("host boom")
	fn := luascript.Func("f", func(*luascript.HostCall) ([]luascript.Value, error) {
		return nil, sentinel
	})

	result, err := instance.Call(chunk, luascript.CallOptions{}, fn)
	require.NoError(t, err)
	require.Len(t, result.CallbackErrors, 1)
	require.ErrorIs(t, result.CallbackErrors[0], sentinel)
}

func TestVMLimitsSourceBytesIsEnforcedOrAbsent(t *testing.T) {
	// Zero MaxSourceBytes is accepted by NewVM since it is a compile-time cap.
	vmWithoutSourceCap, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.Limits{
			MaxExecutionUnits: 100,
			MaxMemoryBytes:    1024,
		},
	})
	require.NoError(t, err)
	require.NoError(t, vmWithoutSourceCap.Reset(luascript.Limits{}))
	assert.Equal(t, uint64(100), vmWithoutSourceCap.Limits().MaxExecutionUnits)
	assert.Equal(t, uint64(1024), vmWithoutSourceCap.Limits().MaxMemoryBytes)

	// Limits.CompileOptions enforces MaxSourceBytes at compile time.
	limits := luascript.Limits{
		MaxSourceBytes:    1,
		MaxExecutionUnits: 100_000,
		MaxMemoryBytes:    1 << 20,
	}
	_, compileErr := luascript.Compile("big.lua", []byte("return 1 + 2"), limits.CompileOptions())
	require.ErrorIs(t, compileErr, luascript.ErrSourceTooLarge)
}

func TestValueEqualityDoesNotPanic(t *testing.T) {
	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)
	fnChunk, err := luascript.Compile("ret_fn.lua", []byte(`return function() end`), luascript.CompileOptions{})
	require.NoError(t, err)
	fnRes, err := instance.Eval(fnChunk, luascript.CallOptions{})
	require.NoError(t, err)
	unsupported := fnRes.First()
	require.Equal(t, luascript.KindUnsupported, unsupported.Kind())

	values := []luascript.Value{
		luascript.Nil(),
		luascript.Bool(true),
		luascript.Int(42),
		luascript.Float(3.5),
		luascript.String("hello"),
		luascript.Table(map[string]luascript.Value{"a": luascript.Int(1)}),
		luascript.Table(nil),
		luascript.FrozenTable(map[string]luascript.Value{"a": luascript.Int(1)}),
		luascript.List([]luascript.Value{luascript.Int(1)}),
		luascript.List(nil),
		luascript.FrozenList([]luascript.Value{luascript.Int(1)}),
		luascript.Func("cb", func(*luascript.HostCall) ([]luascript.Value, error) { return nil, nil }),
		luascript.Func("nilcb", nil),
		unsupported,
	}

	seen := make(map[luascript.Value]int, len(values))
	for index, value := range values {
		copied := value
		if value != copied {
			t.Fatalf("expected value of kind %v to equal its copy", value.Kind())
		}
		seen[value] = index
	}
	assert.Len(t, seen, len(values))
}

func TestRuntimeErrorCarriesTableErrorValue(t *testing.T) {
	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	chunk, err := luascript.Compile("err_table.lua", []byte(`error({code = 42, msg = "nope"})`), luascript.CompileOptions{})
	require.NoError(t, err)

	_, err = instance.Eval(chunk, luascript.CallOptions{})
	require.Error(t, err)

	var runtimeErr *luascript.RuntimeError
	require.ErrorAs(t, err, &runtimeErr)
	assert.Contains(t, runtimeErr.Message, "table:")
	fields, ok := runtimeErr.Value.AsTable()
	require.True(t, ok)
	assert.Equal(t, luascript.Int(42), fields["code"])
	assert.Equal(t, luascript.String("nope"), fields["msg"])

	// Cyclic error table does not panic; Value degrades to Nil().
	cyclicChunk, err := luascript.Compile("err_cyclic.lua", []byte(`local t = {}; t.self = t; error(t)`), luascript.CompileOptions{})
	require.NoError(t, err)
	_, err = instance.Eval(cyclicChunk, luascript.CallOptions{})
	require.Error(t, err)
	var cyclicRuntimeErr *luascript.RuntimeError
	require.ErrorAs(t, err, &cyclicRuntimeErr)
	assert.True(t, cyclicRuntimeErr.Value.IsNil())
}

func TestHostCallbackPanicIsTypedAndCarriesStack(t *testing.T) {
	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	chunk, err := luascript.Compile("panic_cb.lua", []byte(`return function(f) return pcall(f) end`), luascript.CompileOptions{})
	require.NoError(t, err)

	writeToMap := func(target map[string]int) {
		target["boom"] = 1
	}
	fn := luascript.Func("f", func(*luascript.HostCall) ([]luascript.Value, error) {
		writeToMap(nil)
		return nil, nil
	})

	_, err = instance.Call(chunk, luascript.CallOptions{}, fn)
	require.Error(t, err)

	var panicErr *luascript.PanicError
	require.ErrorAs(t, err, &panicErr)
	assert.NotNil(t, panicErr.Value)
	assert.Contains(t, panicErr.Error(), "nil map")
	assert.Contains(t, string(panicErr.Stack), "TestHostCallbackPanicIsTypedAndCarriesStack")

	// VM stays usable after a recovered host callback panic.
	okChunk, err := luascript.Compile("after_panic.lua", []byte(`return 2 + 2`), luascript.CompileOptions{})
	require.NoError(t, err)
	res, err := instance.Eval(okChunk, luascript.CallOptions{})
	require.NoError(t, err)
	assert.Equal(t, luascript.Int(4), res.First())
}

func TestLooseDecodeSharedTableIsNotDuplicated(t *testing.T) {
	instance, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
	require.NoError(t, err)

	chunk, err := luascript.Compile("shared_dag.lua", []byte(`
		local a = {leaf = 1}
		for i = 1, 8 do
			a = {x = a, y = a}
		end
		return a
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	res, err := instance.Eval(chunk, luascript.CallOptions{})
	require.NoError(t, err)
	assert.Less(t, res.Usage.MemoryBytes, uint64(8*1024))

	fields, ok := res.First().AsTable()
	require.True(t, ok)
	assert.Equal(t, fields["x"], fields["y"])
}

func TestHostCallChargeAfterReturnDoesNotAffectLaterCall(t *testing.T) {
	instance, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
	require.NoError(t, err)

	chunk, err := luascript.Compile("host_charge.lua", []byte(`return function(f) return f() end`), luascript.CompileOptions{})
	require.NoError(t, err)

	var saved *luascript.HostCall
	var copied luascript.HostCall
	fn1 := luascript.Func("f1", func(call *luascript.HostCall) ([]luascript.Value, error) {
		saved = call
		copied = *call
		return []luascript.Value{luascript.Int(1)}, nil
	})

	res1, err := instance.Call(chunk, luascript.CallOptions{}, fn1)
	require.NoError(t, err)
	require.NotNil(t, saved)

	// Charging after the call returns must be ignored.
	saved.ChargeExecution(1_000_000_000)
	saved.ChargeMemory(1_000_000_000)
	copied.ChargeExecution(1_000_000_000)
	copied.ChargeMemory(1_000_000_000)

	// Charging a copied stale HostCall during a subsequent call must not bill the later call.
	fn2 := luascript.Func("f2", func(*luascript.HostCall) ([]luascript.Value, error) {
		copied.ChargeExecution(1_000_000_000)
		copied.ChargeMemory(1_000_000_000)
		return []luascript.Value{luascript.Int(2)}, nil
	})

	res2, err := instance.Call(chunk, luascript.CallOptions{}, fn2)
	require.NoError(t, err)
	assert.Equal(t, luascript.Int(2), res2.First())
	assert.Equal(t, res1.Usage.ExecutionUnits, res2.Usage.ExecutionUnits)
}

func TestUsageNeverExceedsDeclaredMemoryLimit(t *testing.T) {
	const limit uint64 = 65536
	instance, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.Limits{
			MaxExecutionUnits: luascript.DefaultMaxExecutionUnits,
			MaxMemoryBytes:    limit,
		},
	})
	require.NoError(t, err)

	chunk, err := luascript.Compile("rep_oom.lua", []byte(`return ("a"):rep(50000000)`), luascript.CompileOptions{})
	require.NoError(t, err)

	res, err := instance.Eval(chunk, luascript.CallOptions{})
	require.ErrorIs(t, err, luascript.ErrMemoryLimitExceeded)
	assert.LessOrEqual(t, res.Usage.MemoryBytes, limit)
	assert.NotContains(t, err.Error(), "memory limit exceeded: memory limit exceeded")
}

func ExampleTable_mutationsAreCallLocal() {
	instance, err := luascript.NewVM(luascript.VMOptions{})
	if err != nil {
		panic(err)
	}
	chunk, err := luascript.Compile("mutate.lua", []byte(`
		return function(s)
			s.hp = 1
			s.added = 2
			return s.hp
		end
	`), luascript.CompileOptions{})
	if err != nil {
		panic(err)
	}

	backing := map[string]luascript.Value{"hp": luascript.Int(100)}
	state := luascript.Table(backing)

	res, err := instance.Call(chunk, luascript.CallOptions{}, state)
	if err != nil {
		panic(err)
	}

	scriptHP, _ := res.First().AsInt()
	backingHP, _ := backing["hp"].AsInt()
	stateFields, _ := state.AsTable()
	stateHP, _ := stateFields["hp"].AsInt()

	fmt.Printf("script=%d backing=%d state=%d backingLen=%d stateLen=%d\n",
		scriptHP, backingHP, stateHP, len(backing), len(stateFields))
	// Output:
	// script=1 backing=100 state=100 backingLen=1 stateLen=1
}
