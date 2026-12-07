package luascript_test

import (
	"errors"
	"fmt"
	"maps"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

func collectTableEntries(value luascript.Value) map[string]luascript.Value {
	collected := maps.Collect(value.TableEntries())
	if collected == nil {
		return map[string]luascript.Value{}
	}
	return collected
}

func TestValueTableInspectNonTableKinds(t *testing.T) {
	handleType, err := luascript.NewHandleType("InspectHandle", luascript.HandleTypeOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)
	unsupportedChunk, err := luascript.Compile("unsupported_fn.lua", []byte(`return function() end`), luascript.CompileOptions{})
	require.NoError(t, err)
	unsupportedResult, err := instance.Eval(unsupportedChunk, luascript.CallOptions{})
	require.NoError(t, err)
	require.Equal(t, luascript.KindUnsupported, unsupportedResult.First().Kind())

	nonTables := []struct {
		name  string
		value luascript.Value
	}{
		{name: "nil", value: luascript.Nil()},
		{name: "bool", value: luascript.Bool(true)},
		{name: "int", value: luascript.Int(42)},
		{name: "float", value: luascript.Float(3.5)},
		{name: "string", value: luascript.String("hello")},
		{name: "list", value: luascript.List([]luascript.Value{luascript.Int(1), luascript.Int(2)})},
		{name: "func", value: luascript.Func("noop", func(*luascript.HostCall) ([]luascript.Value, error) { return nil, nil })},
		{name: "handle", value: handleType.New("payload")},
		{name: "unsupported", value: unsupportedResult.First()},
	}

	for _, testCase := range nonTables {
		t.Run(testCase.name, func(t *testing.T) {
			assert.Equal(t, 0, testCase.value.TableLen())

			got, ok := testCase.value.TableGet("any")
			assert.False(t, ok)
			assert.True(t, got.IsNil())

			count := 0
			for range testCase.value.TableEntries() {
				count++
			}
			assert.Equal(t, 0, count)

			assert.NotPanics(t, func() {
				testCase.value.TableEntries()(nil)
			})
		})
	}
}

func TestValueTableInspectEmptyTables(t *testing.T) {
	nonStrictVM, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)
	strictVM, err := luascript.NewStrictVM(luascript.VMOptions{})
	require.NoError(t, err)
	emptyChunk, err := luascript.Compile("empty_inspect.lua", []byte(`return {}`), luascript.CompileOptions{})
	require.NoError(t, err)

	nonStrictEmpty, err := nonStrictVM.Eval(emptyChunk, luascript.CallOptions{})
	require.NoError(t, err)
	strictEmpty, err := strictVM.Eval(emptyChunk, luascript.CallOptions{})
	require.NoError(t, err)
	pinnedEmpty, err := nonStrictVM.Pin(luascript.FrozenTable(nil))
	require.NoError(t, err)

	empties := []struct {
		name  string
		value luascript.Value
	}{
		{name: "Table(nil)", value: luascript.Table(nil)},
		{name: "Table(empty)", value: luascript.Table(map[string]luascript.Value{})},
		{name: "FrozenTable(nil)", value: luascript.FrozenTable(nil)},
		{name: "FrozenTable(empty)", value: luascript.FrozenTable(map[string]luascript.Value{})},
		{name: "PinnedEmpty", value: pinnedEmpty},
		{name: "DecodedNonStrict", value: nonStrictEmpty.First()},
		{name: "DecodedStrict", value: strictEmpty.First()},
	}

	for _, testCase := range empties {
		t.Run(testCase.name, func(t *testing.T) {
			assert.Equal(t, luascript.KindTable, testCase.value.Kind())
			assert.Equal(t, 0, testCase.value.TableLen())

			got, ok := testCase.value.TableGet("missing")
			assert.False(t, ok)
			assert.True(t, got.IsNil())

			count := 0
			for range testCase.value.TableEntries() {
				count++
			}
			assert.Equal(t, 0, count)
		})
	}
}

func TestValueTableInspectRepresentations(t *testing.T) {
	smallFields := map[string]luascript.Value{
		"reason":  luascript.String("low_hp"),
		"hp":      luascript.Int(15),
		"urgent":  luascript.Bool(true),
		"nil_val": luascript.Nil(),
	}

	largeFields := make(map[string]luascript.Value, 12)
	for index := range 12 {
		largeFields[fmt.Sprintf("key_%02d", index)] = luascript.Int(int64(index * 10))
	}
	largeFields["nil_val"] = luascript.Nil()

	nonStrictVM, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)
	strictVM, err := luascript.NewStrictVM(luascript.VMOptions{})
	require.NoError(t, err)

	decodeTable := func(instance *luascript.VM, source string) luascript.Value {
		chunk, compileErr := luascript.Compile("decode.lua", []byte(source), luascript.CompileOptions{})
		require.NoError(t, compileErr)
		result, evalErr := instance.Eval(chunk, luascript.CallOptions{})
		require.NoError(t, evalErr)
		return result.First()
	}

	smallLua := `return { reason = "low_hp", hp = 15, urgent = true }`
	smallDecodedExpected := map[string]luascript.Value{
		"reason": luascript.String("low_hp"),
		"hp":     luascript.Int(15),
		"urgent": luascript.Bool(true),
	}

	boundary8Lua := `return { k1=1, k2=2, k3=3, k4=4, k5=5, k6=6, k7=7, k8=8 }`
	boundary8Expected := map[string]luascript.Value{
		"k1": luascript.Int(1), "k2": luascript.Int(2), "k3": luascript.Int(3), "k4": luascript.Int(4),
		"k5": luascript.Int(5), "k6": luascript.Int(6), "k7": luascript.Int(7), "k8": luascript.Int(8),
	}

	boundary9Lua := `return { k1=1, k2=2, k3=3, k4=4, k5=5, k6=6, k7=7, k8=8, k9=9 }`
	boundary9Expected := map[string]luascript.Value{
		"k1": luascript.Int(1), "k2": luascript.Int(2), "k3": luascript.Int(3), "k4": luascript.Int(4),
		"k5": luascript.Int(5), "k6": luascript.Int(6), "k7": luascript.Int(7), "k8": luascript.Int(8),
		"k9": luascript.Int(9),
	}

	pinnedSmall, err := nonStrictVM.Pin(luascript.FrozenTable(smallFields))
	require.NoError(t, err)
	pinnedLarge, err := nonStrictVM.Pin(luascript.FrozenTable(largeFields))
	require.NoError(t, err)

	cases := []struct {
		name     string
		value    luascript.Value
		expected map[string]luascript.Value
	}{
		{name: "TableSmall", value: luascript.Table(smallFields), expected: smallFields},
		{name: "TableLarge", value: luascript.Table(largeFields), expected: largeFields},
		{name: "FrozenTableSmall", value: luascript.FrozenTable(smallFields), expected: smallFields},
		{name: "FrozenTableLarge", value: luascript.FrozenTable(largeFields), expected: largeFields},
		{name: "PinnedSmall", value: pinnedSmall, expected: smallFields},
		{name: "PinnedLarge", value: pinnedLarge, expected: largeFields},
		{name: "DecodedNonStrictSmall", value: decodeTable(nonStrictVM, smallLua), expected: smallDecodedExpected},
		{name: "DecodedStrictSmall", value: decodeTable(strictVM, smallLua), expected: smallDecodedExpected},
		{name: "DecodedNonStrict8Keys", value: decodeTable(nonStrictVM, boundary8Lua), expected: boundary8Expected},
		{name: "DecodedStrict8Keys", value: decodeTable(strictVM, boundary8Lua), expected: boundary8Expected},
		{name: "DecodedNonStrict9Keys", value: decodeTable(nonStrictVM, boundary9Lua), expected: boundary9Expected},
		{name: "DecodedStrict9Keys", value: decodeTable(strictVM, boundary9Lua), expected: boundary9Expected},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			assert.Equal(t, len(testCase.expected), testCase.value.TableLen())

			for key, want := range testCase.expected {
				got, ok := testCase.value.TableGet(key)
				require.True(t, ok, "expected key %q to exist", key)
				assert.Equal(t, want, got, "mismatch for key %q", key)
			}

			missing, ok := testCase.value.TableGet("definitely_missing")
			assert.False(t, ok)
			assert.True(t, missing.IsNil())

			collected := collectTableEntries(testCase.value)
			assert.Equal(t, testCase.expected, collected)

			asTable, isTable := testCase.value.AsTable()
			require.True(t, isTable)
			assert.Equal(t, testCase.expected, asTable)

			// Early stop in TableEntries must stop immediately.
			seen := 0
			for range testCase.value.TableEntries() {
				seen++
				if seen == 2 {
					break
				}
			}
			assert.Equal(t, 2, seen)

			// Calling iterator with nil yield must not panic.
			assert.NotPanics(t, func() {
				testCase.value.TableEntries()(nil)
			})
		})
	}
}

func TestValueTableInspectMutationIsolation(t *testing.T) {
	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)
	chunk, err := luascript.Compile("iso.lua", []byte(`return { reason = "retreat", hp = 20 }`), luascript.CompileOptions{})
	require.NoError(t, err)
	decoded, err := instance.Eval(chunk, luascript.CallOptions{})
	require.NoError(t, err)

	values := []luascript.Value{
		luascript.Table(map[string]luascript.Value{"reason": luascript.String("retreat"), "hp": luascript.Int(20)}),
		luascript.FrozenTable(map[string]luascript.Value{"reason": luascript.String("retreat"), "hp": luascript.Int(20)}),
		decoded.First(),
	}

	for _, value := range values {
		copied, ok := value.AsTable()
		require.True(t, ok)
		copied["reason"] = luascript.String("mutated")
		copied["injected"] = luascript.Bool(true)
		delete(copied, "hp")

		assert.Equal(t, 2, value.TableLen())
		reason, hasReason := value.TableGet("reason")
		require.True(t, hasReason)
		reasonStr, isStr := reason.AsString()
		require.True(t, isStr)
		assert.Equal(t, "retreat", reasonStr)

		hp, hasHP := value.TableGet("hp")
		require.True(t, hasHP)
		hpInt, isInt := hp.AsInt()
		require.True(t, isInt)
		assert.Equal(t, int64(20), hpInt)

		_, hasInjected := value.TableGet("injected")
		assert.False(t, hasInjected)
	}
}

func TestValueCompactTableRoundTripAndDeterminism(t *testing.T) {
	decodeChunk, err := luascript.Compile("decode_nested.lua", []byte(`
		return {
			z = 3,
			a = 1,
			nested = { beta = "b", alpha = "a" },
		}
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	roundTripChunk, err := luascript.Compile("round_trip.lua", []byte(`
		return function(payload)
			return payload.a + payload.z, payload.nested.alpha .. ":" .. payload.nested.beta
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
	require.NoError(t, err)

	decodedResult, err := instance.Eval(decodeChunk, luascript.CallOptions{})
	require.NoError(t, err)
	decodedValue := decodedResult.First()

	// Verify nested read-only inspection without AsTable.
	nestedVal, ok := decodedValue.TableGet("nested")
	require.True(t, ok)
	assert.Equal(t, 2, nestedVal.TableLen())
	alphaVal, ok := nestedVal.TableGet("alpha")
	require.True(t, ok)
	assert.Equal(t, luascript.String("a"), alphaVal)

	// Pass decoded compact table back into Lua and verify deterministic usage and results.
	firstRun, err := instance.Call(roundTripChunk, luascript.CallOptions{}, decodedValue)
	require.NoError(t, err)
	secondRun, err := instance.Call(roundTripChunk, luascript.CallOptions{}, decodedValue)
	require.NoError(t, err)

	assert.Equal(t, luascript.Int(4), firstRun.Values[0])
	assert.Equal(t, luascript.String("a:b"), firstRun.Values[1])
	assert.Equal(t, firstRun.Values, secondRun.Values)
	assert.Equal(t, firstRun.Usage, secondRun.Usage)

	// Passing a decoded compact table inside a FrozenTable enforces immutability in Lua.
	mutateChunk, err := luascript.Compile("mutate_nested.lua", []byte(`
		return function(wrapper)
			wrapper.payload.a = 99
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	frozenWrapper := luascript.FrozenTable(map[string]luascript.Value{
		"payload": decodedValue,
	})
	_, mutateErr := instance.Call(mutateChunk, luascript.CallOptions{}, frozenWrapper)
	require.Error(t, mutateErr)
}

func TestValueCompactTableIdentityAndDecoderSpills(t *testing.T) {
	t.Run("distinct compact tables compare by identity and work as map keys", func(t *testing.T) {
		instance, err := luascript.NewVM(luascript.VMOptions{})
		require.NoError(t, err)
		chunk, err := luascript.Compile("pair.lua", []byte(`return { x = 1 }, { x = 1 }`), luascript.CompileOptions{})
		require.NoError(t, err)

		res, err := instance.Eval(chunk, luascript.CallOptions{})
		require.NoError(t, err)
		first, second := res.Values[0], res.Values[1]

		if first == second {
			t.Fatal("expected distinct decoded compact tables to compare unequal by identity")
		}
		if first != first {
			t.Fatal("expected decoded compact table to compare equal to itself")
		}

		lookup := map[luascript.Value]int{
			first:  1,
			second: 2,
		}
		assert.Equal(t, 1, lookup[first])
		assert.Equal(t, 2, lookup[second])
	})

	t.Run("decoder inline active and memo arrays spill cleanly beyond capacity", func(t *testing.T) {
		nonStrictVM, err := luascript.NewVM(luascript.VMOptions{})
		require.NoError(t, err)
		strictVM, err := luascript.NewStrictVM(luascript.VMOptions{})
		require.NoError(t, err)

		// Depth 7 nested table forces activeSmall (cap 4), memoSmall (cap 4), and seenSmall (cap 4) to spill.
		deepChunk, err := luascript.Compile("deep.lua", []byte(`
			local t = { leaf = "ok" }
			for i = 1, 7 do
				t = { child = t, depth = i }
			end
			return t
		`), luascript.CompileOptions{})
		require.NoError(t, err)

		for _, instance := range []*luascript.VM{nonStrictVM, strictVM} {
			res, evalErr := instance.Eval(deepChunk, luascript.CallOptions{})
			require.NoError(t, evalErr)
			current := res.First()
			for expectedDepth := int64(7); expectedDepth >= 1; expectedDepth-- {
				depthVal, ok := current.TableGet("depth")
				require.True(t, ok)
				assert.Equal(t, luascript.Int(expectedDepth), depthVal)
				current, ok = current.TableGet("child")
				require.True(t, ok)
			}
			leafVal, ok := current.TableGet("leaf")
			require.True(t, ok)
			assert.Equal(t, luascript.String("ok"), leafVal)
		}

		// Cycle deeper than inline activeSmall cap is still caught.
		deepCycleChunk, err := luascript.Compile("deep_cycle.lua", []byte(`
			local root = { depth = 1 }
			local cur = root
			for i = 2, 7 do
				local nextNode = { depth = i }
				cur.child = nextNode
				cur = nextNode
			end
			cur.child = root
			return root
		`), luascript.CompileOptions{})
		require.NoError(t, err)

		for _, instance := range []*luascript.VM{nonStrictVM, strictVM} {
			_, evalErr := instance.Eval(deepCycleChunk, luascript.CallOptions{})
			require.ErrorIs(t, evalErr, luascript.ErrUnsupportedValue)
		}
	})

	t.Run("looseTable key collision caught in compact and spilled modes", func(t *testing.T) {
		instance, err := luascript.NewVM(luascript.VMOptions{})
		require.NoError(t, err)

		compactCollision, err := luascript.Compile("compact_collision.lua", []byte(`
			return { [1] = "int", ["1"] = "str" }
		`), luascript.CompileOptions{})
		require.NoError(t, err)
		_, err = instance.Eval(compactCollision, luascript.CallOptions{})
		require.ErrorIs(t, err, luascript.ErrUnsupportedValue)

		spilledCollision, err := luascript.Compile("spilled_collision.lua", []byte(`
			return {
				[1] = "int", a = 1, b = 2, c = 3, d = 4,
				e = 5, f = 6, g = 7, h = 8, ["1"] = "str",
			}
		`), luascript.CompileOptions{})
		require.NoError(t, err)
		_, err = instance.Eval(spilledCollision, luascript.CallOptions{})
		require.ErrorIs(t, err, luascript.ErrUnsupportedValue)
	})

	t.Run("sparse integer table decodes as compact KindTable", func(t *testing.T) {
		instance, err := luascript.NewVM(luascript.VMOptions{})
		require.NoError(t, err)

		sparseChunk, err := luascript.Compile("sparse.lua", []byte(`return { [2] = "two", [5] = "five" }`), luascript.CompileOptions{})
		require.NoError(t, err)
		res, err := instance.Eval(sparseChunk, luascript.CallOptions{})
		require.NoError(t, err)

		val := res.First()
		assert.Equal(t, luascript.KindTable, val.Kind())
		assert.Equal(t, 2, val.TableLen())
		two, ok := val.TableGet("2")
		require.True(t, ok)
		assert.Equal(t, luascript.String("two"), two)
		five, ok := val.TableGet("5")
		require.True(t, ok)
		assert.Equal(t, luascript.String("five"), five)
	})
}

func TestValueTableInspectZeroAllocations(t *testing.T) {
	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)
	chunk, err := luascript.Compile("zero_alloc.lua", []byte(`
		return { reason = "low_hp", hp = 15, target = "goblin" }
	`), luascript.CompileOptions{})
	require.NoError(t, err)
	res, err := instance.Eval(chunk, luascript.CallOptions{})
	require.NoError(t, err)

	values := []struct {
		name  string
		value luascript.Value
	}{
		{name: "CompactDecoded", value: res.First()},
		{name: "Table", value: luascript.Table(map[string]luascript.Value{
			"reason": luascript.String("low_hp"),
			"hp":     luascript.Int(15),
			"target": luascript.String("goblin"),
		})},
		{name: "FrozenTable", value: luascript.FrozenTable(map[string]luascript.Value{
			"reason": luascript.String("low_hp"),
			"hp":     luascript.Int(15),
			"target": luascript.String("goblin"),
		})},
	}

	for _, testCase := range values {
		t.Run(testCase.name, func(t *testing.T) {
			allocs := testing.AllocsPerRun(100, func() {
				length := testCase.value.TableLen()
				if length != 3 {
					t.Fatalf("unexpected len %d", length)
				}
				val, ok := testCase.value.TableGet("hp")
				if !ok {
					t.Fatal("missing hp")
				}
				if num, isInt := val.AsInt(); !isInt || num != 15 {
					t.Fatalf("unexpected hp %v", val)
				}
				count := 0
				for key, entry := range testCase.value.TableEntries() {
					if key != "" && !entry.IsNil() {
						count++
					}
				}
				if count != 3 {
					t.Fatalf("unexpected count %d", count)
				}
			})
			assert.Zero(t, allocs, "read-only table inspection should allocate 0 times")
		})
	}
}

func TestValueTableInspectConcurrentReads(t *testing.T) {
	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)
	decodeChunk, err := luascript.Compile("concurrent_decode.lua", []byte(`
		return { reason = "retreat", hp = 15, x = 10, y = 20 }
	`), luascript.CompileOptions{})
	require.NoError(t, err)
	res, err := instance.Eval(decodeChunk, luascript.CallOptions{})
	require.NoError(t, err)
	shared := res.First()

	readChunk, err := luascript.Compile("concurrent_read.lua", []byte(`
		return function(tbl) return tbl.hp + tbl.x + tbl.y end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	var waitGroup sync.WaitGroup
	errCh := make(chan error, 8)
	for range 8 {
		waitGroup.Go(func() {
			workerVM, vmErr := luascript.NewVM(luascript.VMOptions{})
			if vmErr != nil {
				errCh <- vmErr
				return
			}
			for range 25 {
				if shared.TableLen() != 4 {
					errCh <- errors.New("unexpected TableLen")
					return
				}
				hpVal, ok := shared.TableGet("hp")
				if !ok {
					errCh <- errors.New("missing hp")
					return
				}
				if hp, isInt := hpVal.AsInt(); !isInt || hp != 15 {
					errCh <- fmt.Errorf("unexpected hp %v", hpVal)
					return
				}
				seen := 0
				for range shared.TableEntries() {
					seen++
				}
				if seen != 4 {
					errCh <- fmt.Errorf("unexpected entry count %d", seen)
					return
				}
				cloned, ok := shared.AsTable()
				if !ok {
					errCh <- errors.New("AsTable failed")
					return
				}
				maps.DeleteFunc(cloned, func(string, luascript.Value) bool { return true })
				callRes, callErr := workerVM.Call(readChunk, luascript.CallOptions{}, shared)
				if callErr != nil {
					errCh <- callErr
					return
				}
				if sum, isInt := callRes.First().AsInt(); !isInt || sum != 45 {
					errCh <- fmt.Errorf("unexpected sum %v", callRes.First())
					return
				}
			}
		})
	}
	waitGroup.Wait()
	close(errCh)
	for workerErr := range errCh {
		require.NoError(t, workerErr)
	}
}

func BenchmarkHostCallTableArgAsTable(b *testing.B) {
	chunk, err := luascript.Compile("bench_table_arg.lua", []byte(`
		return function(emit)
			emit("retreat", { reason = "low_hp", hp = 15 })
		end
	`), luascript.CompileOptions{})
	if err != nil {
		b.Fatal(err)
	}
	instance, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
	if err != nil {
		b.Fatal(err)
	}
	var sinkInt int64
	var sinkStr string
	emit := luascript.Func("emit", func(call *luascript.HostCall) ([]luascript.Value, error) {
		fields, ok := call.Arg(1).AsTable()
		if !ok {
			return nil, errors.New("expected table")
		}
		for key, entry := range fields {
			switch key {
			case "hp":
				sinkInt, _ = entry.AsInt()
			case "reason":
				sinkStr, _ = entry.AsString()
			}
		}
		return nil, nil
	})

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, callErr := instance.Call(chunk, luascript.CallOptions{}, emit); callErr != nil {
			b.Fatal(callErr)
		}
	}
	if sinkInt != 15 || sinkStr != "low_hp" {
		b.Fatalf("unexpected sink values: %d %q", sinkInt, sinkStr)
	}
}

func BenchmarkHostCallTableArgReadOnly(b *testing.B) {
	chunk, err := luascript.Compile("bench_table_arg_ro.lua", []byte(`
		return function(emit)
			emit("retreat", { reason = "low_hp", hp = 15 })
		end
	`), luascript.CompileOptions{})
	if err != nil {
		b.Fatal(err)
	}
	instance, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
	if err != nil {
		b.Fatal(err)
	}
	var sinkInt int64
	var sinkStr string
	emit := luascript.Func("emit", func(call *luascript.HostCall) ([]luascript.Value, error) {
		payload := call.Arg(1)
		if payload.Kind() != luascript.KindTable {
			return nil, errors.New("expected table")
		}
		for key, entry := range payload.TableEntries() {
			switch key {
			case "hp":
				sinkInt, _ = entry.AsInt()
			case "reason":
				sinkStr, _ = entry.AsString()
			}
		}
		return nil, nil
	})

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, callErr := instance.Call(chunk, luascript.CallOptions{}, emit); callErr != nil {
			b.Fatal(callErr)
		}
	}
	if sinkInt != 15 || sinkStr != "low_hp" {
		b.Fatalf("unexpected sink values: %d %q", sinkInt, sinkStr)
	}
}

func BenchmarkValueTableInspectDirect(b *testing.B) {
	instance, err := luascript.NewVM(luascript.VMOptions{})
	if err != nil {
		b.Fatal(err)
	}
	chunk, err := luascript.Compile("bench_direct.lua", []byte(`
		return { reason = "low_hp", hp = 15, target = "goblin", urgency = 2 }
	`), luascript.CompileOptions{})
	if err != nil {
		b.Fatal(err)
	}
	res, err := instance.Eval(chunk, luascript.CallOptions{})
	if err != nil {
		b.Fatal(err)
	}
	tableValue := res.First()

	b.Run("AsTable", func(b *testing.B) {
		b.ReportAllocs()
		var total int64
		for range b.N {
			fields, ok := tableValue.AsTable()
			if !ok {
				b.Fatal("expected table")
			}
			for _, entry := range fields {
				if num, isInt := entry.AsInt(); isInt {
					total += num
				}
			}
		}
		if total == 0 {
			b.Fatal("unexpected zero total")
		}
	})

	b.Run("TableEntries", func(b *testing.B) {
		b.ReportAllocs()
		var total int64
		for range b.N {
			for _, entry := range tableValue.TableEntries() {
				if num, isInt := entry.AsInt(); isInt {
					total += num
				}
			}
		}
		if total == 0 {
			b.Fatal("unexpected zero total")
		}
	})

	b.Run("TableGet", func(b *testing.B) {
		b.ReportAllocs()
		var total int64
		for range b.N {
			if hp, ok := tableValue.TableGet("hp"); ok {
				if num, isInt := hp.AsInt(); isInt {
					total += num
				}
			}
			if urgency, ok := tableValue.TableGet("urgency"); ok {
				if num, isInt := urgency.AsInt(); isInt {
					total += num
				}
			}
		}
		if total == 0 {
			b.Fatal("unexpected zero total")
		}
	})
}
