package luascript_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

func TestHostCallTableArgTypedAccessorsAndSequence(t *testing.T) {
	chunk, err := luascript.Compile("table_view_basic.lua", []byte(`
		return function(inspect)
			return inspect({
				reason = "low_hp",
				hp = 15,
				ratio = 0.25,
				urgent = true,
				nested = { zone = "crypt", level = 3 },
				items = { "potion", { id = "sword", dmg = 12 } },
			})
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	for _, testCase := range []struct {
		name   string
		strict bool
	}{
		{name: "non-strict", strict: false},
		{name: "strict", strict: true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			var instance *luascript.VM
			var vmErr error
			if testCase.strict {
				instance, vmErr = luascript.NewStrictVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
			} else {
				instance, vmErr = luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
			}
			require.NoError(t, vmErr)

			called := false
			inspect := luascript.Func("inspect", func(call *luascript.HostCall) ([]luascript.Value, error) {
				called = true
				tv, ok := call.TableArg(0)
				require.True(t, ok)
				require.True(t, tv.Valid())
				assert.Equal(t, 6, tv.Len())
				assert.Equal(t, 0, tv.SeqLen())

				assert.True(t, tv.Has("reason"))
				assert.False(t, tv.Has("missing"))

				reason, ok := tv.String("reason")
				require.True(t, ok)
				assert.Equal(t, "low_hp", reason)
				_, ok = tv.Int("reason")
				assert.False(t, ok)

				hp, ok := tv.Int("hp")
				require.True(t, ok)
				assert.Equal(t, int64(15), hp)

				// Float widens Lua integer.
				hpFloat, ok := tv.Float("hp")
				require.True(t, ok)
				assert.InDelta(t, 15.0, hpFloat, 0)

				ratio, ok := tv.Float("ratio")
				require.True(t, ok)
				assert.InDelta(t, 0.25, ratio, 0)
				_, ok = tv.Int("ratio")
				assert.False(t, ok)

				urgent, ok := tv.Bool("urgent")
				require.True(t, ok)
				assert.True(t, urgent)

				// Missing key accessors return zero, false.
				_, ok = tv.String("missing")
				assert.False(t, ok)
				_, ok = tv.Int("missing")
				assert.False(t, ok)
				_, ok = tv.Float("missing")
				assert.False(t, ok)
				_, ok = tv.Bool("missing")
				assert.False(t, ok)
				val, ok := tv.Get("missing")
				assert.False(t, ok)
				assert.True(t, val.IsNil())

				// Nested table via zero-copy Table().
				nested, ok := tv.Table("nested")
				require.True(t, ok)
				require.True(t, nested.Valid())
				assert.Equal(t, 2, nested.Len())
				zone, ok := nested.String("zone")
				require.True(t, ok)
				assert.Equal(t, "crypt", zone)
				level, ok := nested.Int("level")
				require.True(t, ok)
				assert.Equal(t, int64(3), level)

				// Nested sequence via Table() + GetIndex() + TableIndex().
				items, ok := tv.Table("items")
				require.True(t, ok)
				assert.Equal(t, 2, items.Len())
				assert.Equal(t, 2, items.SeqLen())

				first, ok := items.GetIndex(1)
				require.True(t, ok)
				firstStr, ok := first.AsString()
				require.True(t, ok)
				assert.Equal(t, "potion", firstStr)

				second, ok := items.TableIndex(2)
				require.True(t, ok)
				id, ok := second.String("id")
				require.True(t, ok)
				assert.Equal(t, "sword", id)
				dmg, ok := second.Int("dmg")
				require.True(t, ok)
				assert.Equal(t, int64(12), dmg)

				// Out-of-bounds sequence index.
				missingIdx, ok := items.GetIndex(99)
				assert.False(t, ok)
				assert.True(t, missingIdx.IsNil())
				_, ok = items.TableIndex(1)
				assert.False(t, ok)

				// Get on nested table returns decoded Value.
				decodedNested, ok := tv.Get("nested")
				require.True(t, ok)
				assert.Equal(t, luascript.KindTable, decodedNested.Kind())
				decodedZone, ok := decodedNested.TableGet("zone")
				require.True(t, ok)
				assert.Equal(t, luascript.String("crypt"), decodedZone)

				return []luascript.Value{luascript.Bool(true)}, nil
			})

			res, callErr := instance.Call(chunk, luascript.CallOptions{}, inspect)
			require.NoError(t, callErr)
			assert.True(t, called)
			okVal, isBool := res.First().AsBool()
			require.True(t, isBool)
			assert.True(t, okVal)
		})
	}
}

func TestHostCallTableArgWrongTypesAndBounds(t *testing.T) {
	chunk, err := luascript.Compile("table_view_wrong_types.lua", []byte(`
		return function(fn)
			fn(nil, true, 42, 3.5, "text")
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
	require.NoError(t, err)

	var nilCall *luascript.HostCall
	tv, ok := nilCall.TableArg(0)
	assert.False(t, ok)
	assert.False(t, tv.Valid())

	// Zero TableView operations are safe no-ops.
	var zeroView luascript.TableView
	assert.False(t, zeroView.Valid())
	assert.Equal(t, 0, zeroView.Len())
	assert.Equal(t, 0, zeroView.SeqLen())
	assert.False(t, zeroView.Has("k"))
	_, ok = zeroView.Get("k")
	assert.False(t, ok)
	_, ok = zeroView.String("k")
	assert.False(t, ok)
	_, ok = zeroView.Int("k")
	assert.False(t, ok)
	_, ok = zeroView.Float("k")
	assert.False(t, ok)
	_, ok = zeroView.Bool("k")
	assert.False(t, ok)
	_, ok = zeroView.Table("k")
	assert.False(t, ok)
	_, ok = zeroView.GetIndex(1)
	assert.False(t, ok)
	_, ok = zeroView.TableIndex(1)
	assert.False(t, ok)
	zeroView.ForEach(func(_, _ luascript.Value) bool {
		t.Fatal("should not iterate zero view")
		return true
	})
	zeroView.ForEachString(func(_ string, _ luascript.Value) bool {
		t.Fatal("should not iterate zero view")
		return true
	})

	fn := luascript.Func("fn", func(call *luascript.HostCall) ([]luascript.Value, error) {
		for _, idx := range []int{-1, 0, 1, 2, 3, 4, 5, 100} {
			view, isTable := call.TableArg(idx)
			assert.False(t, isTable, "index %d should not be table", idx)
			assert.False(t, view.Valid())
		}
		return nil, nil
	})

	_, err = instance.Call(chunk, luascript.CallOptions{}, fn)
	require.NoError(t, err)
}

func TestHostCallTableArgForEachAndEarlyStop(t *testing.T) {
	chunk, err := luascript.Compile("table_view_iter.lua", []byte(`
		return function(fn)
			fn({ a = 1, b = "two", c = true, [1] = "first", [2] = "second" })
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
	require.NoError(t, err)

	fn := luascript.Func("fn", func(call *luascript.HostCall) ([]luascript.Value, error) {
		tv, ok := call.TableArg(0)
		require.True(t, ok)
		assert.Equal(t, 5, tv.Len())
		assert.Equal(t, 2, tv.SeqLen())

		allCount := 0
		tv.ForEach(func(k, v luascript.Value) bool {
			allCount++
			assert.False(t, k.IsNil())
			assert.False(t, v.IsNil())
			return true
		})
		assert.Equal(t, 5, allCount)

		// Early stop on ForEach.
		stoppedCount := 0
		tv.ForEach(func(_, _ luascript.Value) bool {
			stoppedCount++
			return stoppedCount < 2
		})
		assert.Equal(t, 2, stoppedCount)

		// ForEachString visits only string keys.
		strEntries := make(map[string]luascript.Value)
		tv.ForEachString(func(k string, v luascript.Value) bool {
			strEntries[k] = v
			return true
		})
		assert.Equal(t, map[string]luascript.Value{
			"a": luascript.Int(1),
			"b": luascript.String("two"),
			"c": luascript.Bool(true),
		}, strEntries)

		// Early stop on ForEachString.
		strStopped := 0
		tv.ForEachString(func(_ string, _ luascript.Value) bool {
			strStopped++
			return false
		})
		assert.Equal(t, 1, strStopped)

		// Nil callback is a safe no-op.
		assert.NotPanics(t, func() {
			tv.ForEach(nil)
			tv.ForEachString(nil)
		})

		return nil, nil
	})

	_, err = instance.Call(chunk, luascript.CallOptions{}, fn)
	require.NoError(t, err)
}

func TestHostCallTableArgInvalidatedAfterCallbackAndSlotReuse(t *testing.T) {
	chunk, err := luascript.Compile("table_view_invalidation.lua", []byte(`
		return function(capture, reuse)
			capture({ key = "secret", child = { inner = 99 } })
			reuse({ key = "new_secret", child = { inner = 123 } })
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	instance, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
	require.NoError(t, err)

	var retainedParent luascript.TableView
	var retainedChild luascript.TableView
	var retainedCall *luascript.HostCall

	capture := luascript.Func("capture", func(call *luascript.HostCall) ([]luascript.Value, error) {
		retainedCall = call
		var ok bool
		retainedParent, ok = call.TableArg(0)
		require.True(t, ok)
		retainedChild, ok = retainedParent.Table("child")
		require.True(t, ok)
		assert.True(t, retainedParent.Valid())
		assert.True(t, retainedChild.Valid())
		return nil, nil
	})

	reuse := luascript.Func("reuse", func(call *luascript.HostCall) ([]luascript.Value, error) {
		// Even while a sibling callback reuses the pooled HostCall slot, the
		// retained TableViews from the earlier callback must remain invalid!
		assert.False(t, retainedParent.Valid())
		assert.False(t, retainedChild.Valid())
		assert.Equal(t, 0, retainedParent.Len())
		_, ok := retainedParent.String("key")
		assert.False(t, ok)
		_, ok = retainedChild.Int("inner")
		assert.False(t, ok)

		// Current callback's own view is valid.
		current, ok := call.TableArg(0)
		require.True(t, ok)
		assert.True(t, current.Valid())
		val, ok := current.String("key")
		require.True(t, ok)
		assert.Equal(t, "new_secret", val)
		return nil, nil
	})

	_, err = instance.Call(chunk, luascript.CallOptions{}, capture, reuse)
	require.NoError(t, err)

	// After Call completes, both retained views and retained HostCall are invalid.
	assert.False(t, retainedParent.Valid())
	assert.False(t, retainedChild.Valid())
	_, ok := retainedCall.TableArg(0)
	assert.False(t, ok)
	assert.Equal(t, 0, retainedParent.Len())
	assert.Equal(t, 0, retainedParent.SeqLen())
	assert.False(t, retainedParent.Has("key"))
	_, ok = retainedParent.String("key")
	assert.False(t, ok)
	_, ok = retainedChild.Int("inner")
	assert.False(t, ok)
}

func TestHostCallTableArgQuotaAndCyclicTableSafety(t *testing.T) {
	t.Run("ForEach respects execution quota on large table", func(t *testing.T) {
		chunk, err := luascript.Compile("table_view_quota.lua", []byte(`
			return function(scan)
				local t = {}
				for i = 1, 200 do
					t["k" .. tostring(i)] = i
				end
				for i = 1, 200 do
					scan(t)
				end
			end
		`), luascript.CompileOptions{})
		require.NoError(t, err)

		instance, err := luascript.NewVM(luascript.VMOptions{
			Limits: luascript.Limits{
				MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
				MaxExecutionUnits: 15_000,
				MaxMemoryBytes:    luascript.DefaultMaxMemoryBytes,
			},
		})
		require.NoError(t, err)

		scan := luascript.Func("scan", func(call *luascript.HostCall) ([]luascript.Value, error) {
			tv, ok := call.TableArg(0)
			if !ok {
				return nil, nil
			}
			tv.ForEachString(func(_ string, _ luascript.Value) bool {
				return true
			})
			return nil, nil
		})

		_, err = instance.Call(chunk, luascript.CallOptions{}, scan)
		require.ErrorIs(t, err, luascript.ErrExecutionLimitExceeded)
	})

	t.Run("non-strict TableView reads cyclic table safely while Arg rejects cycle", func(t *testing.T) {
		chunk, err := luascript.Compile("table_view_cycle.lua", []byte(`
			return function(inspectView, inspectDecoded)
				local t = { name = "loop" }
				t.self = t
				local name = inspectView(t)
				local ok = pcall(inspectDecoded, t)
				return name, ok
			end
		`), luascript.CompileOptions{})
		require.NoError(t, err)

		instance, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
		require.NoError(t, err)

		inspectView := luascript.Func("inspectView", func(call *luascript.HostCall) ([]luascript.Value, error) {
			tv, ok := call.TableArg(0)
			require.True(t, ok)
			name, ok := tv.String("name")
			require.True(t, ok)
			selfView, ok := tv.Table("self")
			require.True(t, ok)
			selfName, ok := selfView.String("name")
			require.True(t, ok)
			assert.Equal(t, name, selfName)
			return []luascript.Value{luascript.String(name)}, nil
		})
		inspectDecoded := luascript.Func("inspectDecoded", func(call *luascript.HostCall) ([]luascript.Value, error) {
			_ = call.Arg(0)
			return nil, nil
		})

		res, callErr := instance.Call(chunk, luascript.CallOptions{}, inspectView, inspectDecoded)
		require.NoError(t, callErr)
		require.Len(t, res.Values, 2)
		assert.Equal(t, luascript.String("loop"), res.Values[0])
		assert.Equal(t, luascript.Bool(false), res.Values[1])
	})
}

func TestHandleFastIndexDispatchEdgeCases(t *testing.T) {
	sentinelErr := errors.New("field lookup boom")

	type actor struct {
		hp     int64
		items  []string
		events int
	}

	actorType, err := luascript.NewHandleType("Actor", luascript.HandleTypeOptions{
		Methods: map[string]luascript.HostFunc{
			"emit": func(call *luascript.HostCall) ([]luascript.Value, error) {
				a := call.Receiver().(*actor)
				eventName, argErr := call.ArgString(1)
				if argErr != nil {
					return nil, argErr
				}
				payload, ok := call.TableArg(2)
				if !ok {
					return nil, errors.New("expected payload table")
				}
				reason, _ := payload.String("reason")
				if eventName == "retreat" && reason == "low_hp" {
					a.events++
				}
				return []luascript.Value{luascript.Int(int64(a.events))}, nil
			},
			"hp": func(call *luascript.HostCall) ([]luascript.Value, error) {
				// Method must take precedence over Index field of the same name.
				return []luascript.Value{luascript.String("method_wins")}, nil
			},
		},
		Index: func(call *luascript.HostCall, field string) (luascript.Value, error) {
			a := call.Receiver().(*actor)
			switch field {
			case "hp":
				return luascript.Int(a.hp), nil
			case "current_hp":
				return luascript.Int(a.hp), nil
			case "fail":
				return luascript.Nil(), sentinelErr
			case "boom":
				panic("index panic")
			default:
				return luascript.Nil(), nil
			}
		},
		IndexInt: func(call *luascript.HostCall, index int64) (luascript.Value, error) {
			a := call.Receiver().(*actor)
			if index >= 1 && int(index) <= len(a.items) {
				return luascript.String(a.items[index-1]), nil
			}
			return luascript.Nil(), nil
		},
	})
	require.NoError(t, err)

	t.Run("method precedence, field reads, integer index, and method with TableArg", func(t *testing.T) {
		chunk, compileErr := luascript.Compile("handle_fast_dispatch.lua", []byte(`
			return function(a)
				local total = 0
				for i = 1, 5 do
					total = total + a.current_hp
					a:emit("retreat", { reason = "low_hp", hp = a.current_hp })
				end
				return total, a:hp(), a[1], a[2], a.missing, a[true]
			end
		`), luascript.CompileOptions{})
		require.NoError(t, compileErr)

		instance, vmErr := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
		require.NoError(t, vmErr)

		a := &actor{hp: 20, items: []string{"bow", "arrow"}}
		res, callErr := instance.Call(chunk, luascript.CallOptions{}, instance.NewHandle(actorType, a))
		require.NoError(t, callErr)
		assert.Equal(t, 5, a.events)
		assert.Equal(t, luascript.Int(100), res.Values[0])
		assert.Equal(t, luascript.String("method_wins"), res.Values[1])
		assert.Equal(t, luascript.String("bow"), res.Values[2])
		assert.Equal(t, luascript.String("arrow"), res.Values[3])
		assert.True(t, res.Values[4].IsNil())
		assert.True(t, res.Values[5].IsNil())
	})

	t.Run("index error preserves sentinel uncaught and is catchable via pcall", func(t *testing.T) {
		uncaughtChunk, compileErr := luascript.Compile("handle_err_uncaught.lua", []byte(`
			return function(a) return a.fail end
		`), luascript.CompileOptions{})
		require.NoError(t, compileErr)

		pcallChunk, compileErr := luascript.Compile("handle_err_pcall.lua", []byte(`
			return function(a)
				local ok, msg = pcall(function() return a.fail end)
				return ok, msg
			end
		`), luascript.CompileOptions{})
		require.NoError(t, compileErr)

		instance, vmErr := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
		require.NoError(t, vmErr)

		a := &actor{hp: 10}
		_, callErr := instance.Call(uncaughtChunk, luascript.CallOptions{}, instance.NewHandle(actorType, a))
		require.ErrorIs(t, callErr, sentinelErr)

		res, callErr := instance.Call(pcallChunk, luascript.CallOptions{}, instance.NewHandle(actorType, a))
		require.NoError(t, callErr)
		assert.Equal(t, luascript.Bool(false), res.Values[0])
		require.Len(t, res.CallbackErrors, 1)
		assert.ErrorIs(t, res.CallbackErrors[0], sentinelErr)
	})

	t.Run("index panic is wrapped as PanicError", func(t *testing.T) {
		panicChunk, compileErr := luascript.Compile("handle_panic.lua", []byte(`
			return function(a) return a.boom end
		`), luascript.CompileOptions{})
		require.NoError(t, compileErr)

		instance, vmErr := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
		require.NoError(t, vmErr)

		a := &actor{hp: 10}
		_, callErr := instance.Call(panicChunk, luascript.CallOptions{}, instance.NewHandle(actorType, a))
		var panicErr *luascript.PanicError
		require.ErrorAs(t, callErr, &panicErr)
		assert.Equal(t, "index panic", panicErr.Value)
	})
}

func BenchmarkHostCallTableArg(b *testing.B) {
	chunk, err := luascript.Compile("bench_table_arg.lua", []byte(`
		return function(emit)
			for i = 1, 20 do
				emit("retreat", { reason = "low_hp", hp = 15, urgent = true, dist = 3.5 })
			end
		end
	`), luascript.CompileOptions{})
	if err != nil {
		b.Fatal(err)
	}

	b.Run("DecodedArg", func(b *testing.B) {
		instance, vmErr := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
		if vmErr != nil {
			b.Fatal(vmErr)
		}
		emit := luascript.Func("emit", func(call *luascript.HostCall) ([]luascript.Value, error) {
			event, argErr := call.ArgString(0)
			if argErr != nil || event == "" {
				return nil, argErr
			}
			payload := call.Arg(1)
			reasonVal, _ := payload.TableGet("reason")
			hpVal, _ := payload.TableGet("hp")
			urgentVal, _ := payload.TableGet("urgent")
			distVal, _ := payload.TableGet("dist")
			_, _ = reasonVal.AsString()
			_, _ = hpVal.AsInt()
			_, _ = urgentVal.AsBool()
			_, _ = distVal.AsFloat()
			return nil, nil
		})
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			if _, callErr := instance.Call(chunk, luascript.CallOptions{}, emit); callErr != nil {
				b.Fatal(callErr)
			}
		}
	})

	b.Run("TableView", func(b *testing.B) {
		instance, vmErr := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
		if vmErr != nil {
			b.Fatal(vmErr)
		}
		emit := luascript.Func("emit", func(call *luascript.HostCall) ([]luascript.Value, error) {
			event, argErr := call.ArgString(0)
			if argErr != nil || event == "" {
				return nil, argErr
			}
			payload, ok := call.TableArg(1)
			if !ok {
				return nil, nil
			}
			_, _ = payload.String("reason")
			_, _ = payload.Int("hp")
			_, _ = payload.Bool("urgent")
			_, _ = payload.Float("dist")
			return nil, nil
		})
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			if _, callErr := instance.Call(chunk, luascript.CallOptions{}, emit); callErr != nil {
				b.Fatal(callErr)
			}
		}
	})
}

func BenchmarkHandleFieldAndMethodDispatch(b *testing.B) {
	type townContext struct {
		hp        int64
		maxHP     int64
		distance  int64
		hasTarget bool
		signals   int
	}

	ctxType, err := luascript.NewHandleType("TownContext", luascript.HandleTypeOptions{
		Methods: map[string]luascript.HostFunc{
			"signal": func(call *luascript.HostCall) ([]luascript.Value, error) {
				ctx := call.Receiver().(*townContext)
				payload, ok := call.TableArg(1)
				if ok {
					if _, hasKind := payload.String("kind"); hasKind {
						ctx.signals++
					}
				}
				return []luascript.Value{luascript.Bool(true)}, nil
			},
			"emit": func(call *luascript.HostCall) ([]luascript.Value, error) {
				ctx := call.Receiver().(*townContext)
				_, _ = call.ArgString(1)
				if payload, ok := call.TableArg(2); ok {
					_, _ = payload.String("reason")
					_, _ = payload.Int("hp")
				}
				ctx.signals++
				return []luascript.Value{luascript.Bool(true)}, nil
			},
		},
		Index: func(call *luascript.HostCall, field string) (luascript.Value, error) {
			ctx := call.Receiver().(*townContext)
			switch field {
			case "hp":
				return luascript.Int(ctx.hp), nil
			case "max_hp":
				return luascript.Int(ctx.maxHP), nil
			case "distance":
				return luascript.Int(ctx.distance), nil
			case "has_target":
				return luascript.Bool(ctx.hasTarget), nil
			default:
				return luascript.Nil(), nil
			}
		},
	})
	if err != nil {
		b.Fatal(err)
	}

	chunk, err := luascript.Compile("bench_town_handle.lua", []byte(`
		return function(ctx)
			for i = 1, 10 do
				if ctx.has_target and ctx.hp < 30 and ctx.distance <= 5 then
					ctx:signal({ kind = "retreat", hp = ctx.hp })
					ctx:emit("retreat", { reason = "low_hp", hp = ctx.hp })
				end
			end
			return "retreat"
		end
	`), luascript.CompileOptions{})
	if err != nil {
		b.Fatal(err)
	}

	instance, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
	if err != nil {
		b.Fatal(err)
	}

	ctx := &townContext{hp: 20, maxHP: 100, distance: 3, hasTarget: true}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, callErr := instance.Call(chunk, luascript.CallOptions{}, instance.NewHandle(ctxType, ctx)); callErr != nil {
			b.Fatal(callErr)
		}
	}
}
