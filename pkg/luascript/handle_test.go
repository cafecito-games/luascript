package luascript_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

type testMob struct {
	id string
	hp int64
}

func newTestMobType(t *testing.T) *luascript.HandleType {
	t.Helper()
	mobType, err := luascript.NewHandleType("Mob", luascript.HandleTypeOptions{
		Methods: map[string]luascript.HostFunc{
			"hp": func(call *luascript.HostCall) ([]luascript.Value, error) {
				raw, err := call.ArgHandle(0, "Mob")
				if err != nil {
					return nil, err
				}
				mob := raw.(*testMob)
				call.ChargeExecution(5)
				return []luascript.Value{luascript.Int(mob.hp)}, nil
			},
			"take_damage": func(call *luascript.HostCall) ([]luascript.Value, error) {
				raw, err := call.ArgHandle(0, "Mob")
				if err != nil {
					return nil, err
				}
				amount, err := call.ArgInt(1)
				if err != nil {
					return nil, err
				}
				mob := raw.(*testMob)
				call.ChargeExecution(10)
				call.ChargeMemory(64)
				mob.hp -= amount
				return []luascript.Value{luascript.Int(mob.hp)}, nil
			},
			"id": func(call *luascript.HostCall) ([]luascript.Value, error) {
				raw, err := call.ArgHandle(0, "Mob")
				if err != nil {
					return nil, err
				}
				mob := raw.(*testMob)
				return []luascript.Value{luascript.String(mob.id)}, nil
			},
		},
	})
	require.NoError(t, err)
	return mobType
}

func TestHandleTypeValidation(t *testing.T) {
	_, err := luascript.NewHandleType("", luascript.HandleTypeOptions{})
	require.Error(t, err)

	_, err = luascript.NewHandleType("Mob", luascript.HandleTypeOptions{
		Methods: map[string]luascript.HostFunc{
			"": func(*luascript.HostCall) ([]luascript.Value, error) { return nil, nil },
		},
	})
	require.Error(t, err)

	_, err = luascript.NewHandleType("Mob", luascript.HandleTypeOptions{
		Methods: map[string]luascript.HostFunc{
			"hp": nil,
		},
	})
	require.Error(t, err)

	mobType, err := luascript.NewHandleType("Mob", luascript.HandleTypeOptions{})
	require.NoError(t, err)
	assert.Equal(t, "Mob", mobType.Name())

	var nilType *luascript.HandleType
	assert.Empty(t, nilType.Name())
	assert.True(t, nilType.New(123).IsNil())
}

func TestHandleMethodDispatchAndQuotaCharging(t *testing.T) {
	mobType := newTestMobType(t)
	mob := &testMob{id: "goblin-1", hp: 50}

	chunk, err := luascript.Compile("mob_tick.lua", []byte(`
		return function(mob)
			local before = mob:hp()
			local after = mob:take_damage(15)
			return before, after, mob:id(), type(mob)
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	result, err := vm.Call(chunk, luascript.CallOptions{}, mobType.New(mob))
	require.NoError(t, err)
	require.Len(t, result.Values, 4)
	assert.Equal(t, luascript.Int(50), result.Values[0])
	assert.Equal(t, luascript.Int(35), result.Values[1])
	assert.Equal(t, luascript.String("goblin-1"), result.Values[2])
	assert.Equal(t, luascript.String("userdata"), result.Values[3])
	assert.Equal(t, int64(35), mob.hp)

	t.Run("execution quota exceeded inside handle method is uncaught by pcall", func(t *testing.T) {
		heavyType, err := luascript.NewHandleType("Heavy", luascript.HandleTypeOptions{
			Methods: map[string]luascript.HostFunc{
				"burn": func(call *luascript.HostCall) ([]luascript.Value, error) {
					call.ChargeExecution(500)
					return nil, nil
				},
			},
		})
		require.NoError(t, err)

		burnChunk, err := luascript.Compile("burn.lua", []byte(`
			return function(h)
				local ok = pcall(function() h:burn() end)
				return ok
			end
		`), luascript.CompileOptions{})
		require.NoError(t, err)

		boundedVM, err := luascript.NewVM(luascript.VMOptions{
			Limits: luascript.Limits{
				MaxSourceBytes:    1024,
				MaxExecutionUnits: 200,
				MaxMemoryBytes:    1 << 20,
			},
		})
		require.NoError(t, err)

		_, err = boundedVM.Call(burnChunk, luascript.CallOptions{}, heavyType.New("x"))
		require.ErrorIs(t, err, luascript.ErrExecutionLimitExceeded)
	})

	t.Run("memory quota exceeded inside handle method is uncaught by pcall", func(t *testing.T) {
		heavyType, err := luascript.NewHandleType("Heavy", luascript.HandleTypeOptions{
			Methods: map[string]luascript.HostFunc{
				"alloc": func(call *luascript.HostCall) ([]luascript.Value, error) {
					call.ChargeMemory(1 << 20)
					return nil, nil
				},
			},
		})
		require.NoError(t, err)

		allocChunk, err := luascript.Compile("alloc.lua", []byte(`
			return function(h)
				local ok = pcall(function() h:alloc() end)
				return ok
			end
		`), luascript.CompileOptions{})
		require.NoError(t, err)

		boundedVM, err := luascript.NewVM(luascript.VMOptions{
			Limits: luascript.Limits{
				MaxSourceBytes:    1024,
				MaxExecutionUnits: 10000,
				MaxMemoryBytes:    64 * 1024,
			},
		})
		require.NoError(t, err)

		_, err = boundedVM.Call(allocChunk, luascript.CallOptions{}, heavyType.New("x"))
		require.ErrorIs(t, err, luascript.ErrMemoryLimitExceeded)
	})
}

func TestHandleIdentityEqualityAndTableKeys(t *testing.T) {
	mobType := newTestMobType(t)
	otherType, err := luascript.NewHandleType("OtherMob", luascript.HandleTypeOptions{})
	require.NoError(t, err)

	mobA := &testMob{id: "a", hp: 10}
	mobB := &testMob{id: "b", hp: 20}

	chunk, err := luascript.Compile("identity.lua", []byte(`
		return function(a1, a2, b, other, container)
			local tbl = {}
			tbl[a1] = "found-a"
			tbl[b] = "found-b"
			return
				a1 == a2,
				rawequal(a1, a2),
				a1 == b,
				a1 == other,
				a1 == container.ref,
				tbl[a2],
				tbl[container.ref],
				tbl[b],
				tostring(a1) == tostring(a2)
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	result, err := vm.Call(
		chunk,
		luascript.CallOptions{},
		mobType.New(mobA),
		mobType.New(mobA),
		mobType.New(mobB),
		otherType.New(mobA),
		luascript.Table(map[string]luascript.Value{
			"ref": mobType.New(mobA),
		}),
	)
	require.NoError(t, err)
	require.Len(t, result.Values, 9)
	assert.Equal(t, luascript.Bool(true), result.Values[0])
	assert.Equal(t, luascript.Bool(true), result.Values[1])
	assert.Equal(t, luascript.Bool(false), result.Values[2])
	assert.Equal(t, luascript.Bool(false), result.Values[3])
	assert.Equal(t, luascript.Bool(true), result.Values[4])
	assert.Equal(t, luascript.String("found-a"), result.Values[5])
	assert.Equal(t, luascript.String("found-a"), result.Values[6])
	assert.Equal(t, luascript.String("found-b"), result.Values[7])
	assert.Equal(t, luascript.Bool(true), result.Values[8])
}

func TestHandleToStringDeterminism(t *testing.T) {
	mobType := newTestMobType(t)
	chunk, err := luascript.Compile("tostring.lua", []byte(`
		return function(a, b)
			return tostring(a), tostring(b)
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	runOnce := func() (string, string) {
		vm, err := luascript.NewVM(luascript.VMOptions{})
		require.NoError(t, err)
		res, err := vm.Call(chunk, luascript.CallOptions{}, mobType.New(&testMob{id: "1"}), mobType.New(&testMob{id: "2"}))
		require.NoError(t, err)
		s1, ok := res.Values[0].AsString()
		require.True(t, ok)
		s2, ok := res.Values[1].AsString()
		require.True(t, ok)
		return s1, s2
	}

	firstA, firstB := runOnce()
	secondA, secondB := runOnce()
	assert.Equal(t, firstA, secondA)
	assert.Equal(t, firstB, secondB)
	assert.NotEqual(t, firstA, firstB)
	assert.True(t, strings.HasPrefix(firstA, "Mob: 0x"), "got %q", firstA)
	assert.True(t, strings.HasPrefix(firstB, "Mob: 0x"), "got %q", firstB)
}

func TestHandleFrozenAndMetatableProtected(t *testing.T) {
	mobType := newTestMobType(t)
	mob := &testMob{id: "goblin", hp: 30}

	chunk, err := luascript.Compile("frozen.lua", []byte(`
		return function(h)
			local okWrite, errWrite = pcall(function() h.hp = 999 end)
			local okNewField, errNewField = pcall(function() h.extra = "x" end)
			local okSetMeta = pcall(setmetatable, h, {})
			local meta = getmetatable(h)
			return okWrite, tostring(errWrite), okNewField, tostring(errNewField), okSetMeta, meta
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	result, err := vm.Call(chunk, luascript.CallOptions{}, mobType.New(mob))
	require.NoError(t, err)
	require.Len(t, result.Values, 6)
	assert.Equal(t, luascript.Bool(false), result.Values[0])
	errWrite, _ := result.Values[1].AsString()
	assert.Contains(t, errWrite, "attempt to modify a read-only handle")
	assert.Equal(t, luascript.Bool(false), result.Values[2])
	errNewField, _ := result.Values[3].AsString()
	assert.Contains(t, errNewField, "attempt to modify a read-only handle")
	assert.Equal(t, luascript.Bool(false), result.Values[4])
	assert.Equal(t, luascript.String("Mob"), result.Values[5])
}

func TestHandleStrictModeRoundTrip(t *testing.T) {
	mobType := newTestMobType(t)
	mob := &testMob{id: "boss", hp: 100}

	var received *testMob
	inspect := luascript.Func("inspect", func(call *luascript.HostCall) ([]luascript.Value, error) {
		raw, err := call.ArgHandle(0, "Mob")
		if err != nil {
			return nil, err
		}
		received = raw.(*testMob)
		return []luascript.Value{call.Arg(0)}, nil
	})

	chunk, err := luascript.Compile("strict.lua", []byte(`
		return function(mob)
			local echoed = inspect(mob)
			assert(echoed == mob)
			return echoed, { target = echoed }
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	strictVM, err := luascript.NewStrictVM(luascript.VMOptions{})
	require.NoError(t, err)

	result, err := strictVM.Call(chunk, luascript.CallOptions{
		Globals: map[string]luascript.Value{
			"inspect": inspect,
		},
	}, mobType.New(mob))
	require.NoError(t, err)
	require.Len(t, result.Values, 2)
	assert.Same(t, mob, received)

	assert.Equal(t, luascript.KindHandle, result.Values[0].Kind())
	assert.Equal(t, "handle", result.Values[0].Kind().String())
	hv, ok := result.Values[0].AsHandle()
	require.True(t, ok)
	assert.Equal(t, "Mob", hv.Type)
	assert.Same(t, mob, hv.Value)

	tbl, ok := result.Values[1].AsTable()
	require.True(t, ok)
	nestedHV, ok := tbl["target"].AsHandle()
	require.True(t, ok)
	assert.Equal(t, "Mob", nestedHV.Type)
	assert.Same(t, mob, nestedHV.Value)
}

func TestHandleArgHandleValidationAndErrors(t *testing.T) {
	mobType := newTestMobType(t)
	tileType, err := luascript.NewHandleType("Tile", luascript.HandleTypeOptions{})
	require.NoError(t, err)

	var seenAny any
	checkAny := luascript.Func("check_any", func(call *luascript.HostCall) ([]luascript.Value, error) {
		val, err := call.ArgHandle(0, "")
		if err != nil {
			return nil, err
		}
		seenAny = val
		return []luascript.Value{luascript.Bool(true)}, nil
	})
	checkMob := luascript.Func("check_mob", func(call *luascript.HostCall) ([]luascript.Value, error) {
		_, err := call.ArgHandle(0, "Mob")
		return nil, err
	})

	chunk, err := luascript.Compile("arg_handle.lua", []byte(`
		return function(mob, tile)
			local ok1 = check_any(tile)
			local ok2, err2 = pcall(check_mob, tile)
			local ok3, err3 = pcall(check_mob, 42)
			local ok4, err4 = pcall(check_any, "nope")
			return ok1, ok2, tostring(err2), ok3, tostring(err3), ok4, tostring(err4)
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	result, err := vm.Call(chunk, luascript.CallOptions{
		Globals: map[string]luascript.Value{
			"check_any": checkAny,
			"check_mob": checkMob,
		},
	}, mobType.New(&testMob{id: "m"}), tileType.New("grass"))
	require.NoError(t, err)
	assert.Equal(t, "grass", seenAny)
	assert.Equal(t, luascript.Bool(true), result.Values[0])
	assert.Equal(t, luascript.Bool(false), result.Values[1])
	err2, _ := result.Values[2].AsString()
	assert.Contains(t, err2, "expected Mob handle, got Tile handle")
	assert.Equal(t, luascript.Bool(false), result.Values[3])
	err3, _ := result.Values[4].AsString()
	assert.Contains(t, err3, "expected Mob handle, got integer")
	assert.Equal(t, luascript.Bool(false), result.Values[5])
	err4, _ := result.Values[6].AsString()
	assert.Contains(t, err4, "expected handle, got string")
}

func TestHandleNonComparableGoValueAndOneOffConstructor(t *testing.T) {
	type wrapper struct {
		data any
	}

	sliceType, err := luascript.NewHandleType("SliceBox", luascript.HandleTypeOptions{
		Methods: map[string]luascript.HostFunc{
			"len": func(call *luascript.HostCall) ([]luascript.Value, error) {
				raw, err := call.ArgHandle(0, "SliceBox")
				if err != nil {
					return nil, err
				}
				return []luascript.Value{luascript.Int(int64(len(raw.([]int))))}, nil
			},
		},
	})
	require.NoError(t, err)

	// Value must remain comparable in Go even when wrapping slices or structs with slice interface fields.
	sliceVal := sliceType.New([]int{1, 2, 3})
	ifaceStructVal := luascript.Handle("", wrapper{data: []int{4, 5}}, map[string]luascript.HostFunc{
		"nil_ignored": nil,
		"count": func(call *luascript.HostCall) ([]luascript.Value, error) {
			raw, err := call.ArgHandle(0, "handle")
			if err != nil {
				return nil, err
			}
			return []luascript.Value{luascript.Int(int64(len(raw.(wrapper).data.([]int))))}, nil
		},
	})
	valueSet := map[luascript.Value]bool{
		sliceVal:       true,
		ifaceStructVal: true,
	}
	assert.True(t, valueSet[sliceVal])
	assert.True(t, valueSet[ifaceStructVal])

	chunk, err := luascript.Compile("noncomp.lua", []byte(`
		return function(s1, s2, s3, w)
			return s1 == s2, s1 == s3, s1:len(), w:count(), getmetatable(w)
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	result, err := vm.Call(
		chunk,
		luascript.CallOptions{},
		sliceVal,
		sliceVal,
		sliceType.New([]int{1, 2, 3}),
		ifaceStructVal,
	)
	require.NoError(t, err)
	assert.Equal(t, luascript.Bool(true), result.Values[0])
	assert.Equal(t, luascript.Bool(false), result.Values[1])
	assert.Equal(t, luascript.Int(3), result.Values[2])
	assert.Equal(t, luascript.Int(2), result.Values[3])
	assert.Equal(t, luascript.String("handle"), result.Values[4])
}

func TestHandleMethodCallbackErrorsAndPanics(t *testing.T) {
	sentinel := errors.New("boom")
	errType, err := luascript.NewHandleType("ErrBox", luascript.HandleTypeOptions{
		Methods: map[string]luascript.HostFunc{
			"fail": func(*luascript.HostCall) ([]luascript.Value, error) {
				return nil, sentinel
			},
			"explode": func(*luascript.HostCall) ([]luascript.Value, error) {
				panic("kaboom")
			},
		},
	})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	uncaughtChunk, err := luascript.Compile("uncaught.lua", []byte(`return function(h) h:fail() end`), luascript.CompileOptions{})
	require.NoError(t, err)
	res, err := vm.Call(uncaughtChunk, luascript.CallOptions{}, errType.New(1))
	require.ErrorIs(t, err, sentinel)
	require.Len(t, res.CallbackErrors, 1)
	require.ErrorIs(t, res.CallbackErrors[0], sentinel)

	caughtChunk, err := luascript.Compile("caught.lua", []byte(`return function(h) return pcall(function() h:fail() end) end`), luascript.CompileOptions{})
	require.NoError(t, err)
	res, err = vm.Call(caughtChunk, luascript.CallOptions{}, errType.New(1))
	require.NoError(t, err)
	assert.Equal(t, luascript.Bool(false), res.First())
	require.Len(t, res.CallbackErrors, 1)
	require.ErrorIs(t, res.CallbackErrors[0], sentinel)

	panicChunk, err := luascript.Compile("panic.lua", []byte(`return function(h) h:explode() end`), luascript.CompileOptions{})
	require.NoError(t, err)
	_, err = vm.Call(panicChunk, luascript.CallOptions{}, errType.New(1))
	var panicErr *luascript.PanicError
	require.ErrorAs(t, err, &panicErr)
	assert.Equal(t, "kaboom", panicErr.Value)
}

func TestHandlePooledVMIsolation(t *testing.T) {
	mobType := newTestMobType(t)
	chunk, err := luascript.Compile("pool.lua", []byte(`
		return function(mob)
			if leaked ~= nil then
				error("leaked global")
			end
			leaked = mob
			return mob:id(), tostring(mob)
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	vm, err := luascript.NewStrictVM(luascript.VMOptions{})
	require.NoError(t, err)

	mob1 := &testMob{id: "first", hp: 10}
	mob2 := &testMob{id: "second", hp: 20}

	res1, err := vm.Call(chunk, luascript.CallOptions{}, mobType.New(mob1))
	require.NoError(t, err)
	assert.Equal(t, luascript.String("first"), res1.Values[0])

	require.NoError(t, vm.Reset(luascript.Limits{}))

	res2, err := vm.Call(chunk, luascript.CallOptions{}, mobType.New(mob2))
	require.NoError(t, err)
	assert.Equal(t, luascript.String("second"), res2.Values[0])
	// After Reset, the fresh call produces the exact same deterministic tostring ID as the first call.
	assert.Equal(t, res1.Values[1], res2.Values[1])
}

type testEntity struct {
	id      string
	x       int64
	y       int64
	hp      int64
	maxHP   int64
	mana    int64
	maxMana int64
	level   int64
	armor   int64
	speed   float64
	alive   bool
	faction string
	stance  string
	name    string
	zone    string
}

type testContext struct {
	tick       int64
	zone       string
	difficulty int64
	distance   int64
	hasTarget  bool
	self       *testEntity
	target     *testEntity
}

func newTestEntityAndContextTypes(t *testing.T) (*luascript.HandleType, *luascript.HandleType) {
	t.Helper()
	entityType, err := luascript.NewHandleType("Entity", luascript.HandleTypeOptions{
		Index: func(call *luascript.HostCall, field string) (luascript.Value, error) {
			entity := call.Receiver().(*testEntity)
			switch field {
			case "id":
				return luascript.String(entity.id), nil
			case "x":
				return luascript.Int(entity.x), nil
			case "y":
				return luascript.Int(entity.y), nil
			case "hp":
				return luascript.Int(entity.hp), nil
			case "max_hp":
				return luascript.Int(entity.maxHP), nil
			case "mana":
				return luascript.Int(entity.mana), nil
			case "max_mana":
				return luascript.Int(entity.maxMana), nil
			case "level":
				return luascript.Int(entity.level), nil
			case "armor":
				return luascript.Int(entity.armor), nil
			case "speed":
				return luascript.Float(entity.speed), nil
			case "alive":
				return luascript.Bool(entity.alive), nil
			case "faction":
				return luascript.String(entity.faction), nil
			case "stance":
				return luascript.String(entity.stance), nil
			case "name":
				return luascript.String(entity.name), nil
			case "zone":
				return luascript.String(entity.zone), nil
			default:
				return luascript.Nil(), nil
			}
		},
	})
	require.NoError(t, err)

	contextType, err := luascript.NewHandleType("Context", luascript.HandleTypeOptions{
		Index: func(call *luascript.HostCall, field string) (luascript.Value, error) {
			ctx := call.Receiver().(*testContext)
			switch field {
			case "tick":
				return luascript.Int(ctx.tick), nil
			case "zone":
				return luascript.String(ctx.zone), nil
			case "difficulty":
				return luascript.Int(ctx.difficulty), nil
			case "distance":
				return luascript.Int(ctx.distance), nil
			case "has_target":
				return luascript.Bool(ctx.hasTarget), nil
			case "self":
				if ctx.self == nil {
					return luascript.Nil(), nil
				}
				return entityType.New(ctx.self), nil
			case "target":
				if ctx.target == nil {
					return luascript.Nil(), nil
				}
				return entityType.New(ctx.target), nil
			default:
				return luascript.Nil(), nil
			}
		},
	})
	require.NoError(t, err)
	return entityType, contextType
}

func TestHandleLazyFieldsAndNestedHandles(t *testing.T) {
	_, contextType := newTestEntityAndContextTypes(t)

	ctx := &testContext{
		tick:      42,
		distance:  4,
		hasTarget: true,
		self: &testEntity{
			id: "hero",
			x:  10,
			y:  20,
			hp: 75,
		},
		target: &testEntity{
			id: "goblin",
			x:  14,
			y:  20,
			hp: 15,
		},
	}

	chunk, err := luascript.Compile("lazy_fields.lua", []byte(`
		return function(ctx)
			local s1 = ctx.self
			local s2 = ctx["self"]
			return
				ctx.tick,
				ctx.self.x,
				ctx.self.y,
				ctx.target.id,
				ctx.missing,
				ctx.self.unknown_field,
				s1 == s2,
				rawequal(s1, s2)
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	result, err := vm.Call(chunk, luascript.CallOptions{}, contextType.New(ctx))
	require.NoError(t, err)
	require.Len(t, result.Values, 8)
	assert.Equal(t, luascript.Int(42), result.Values[0])
	assert.Equal(t, luascript.Int(10), result.Values[1])
	assert.Equal(t, luascript.Int(20), result.Values[2])
	assert.Equal(t, luascript.String("goblin"), result.Values[3])
	assert.True(t, result.Values[4].IsNil())
	assert.True(t, result.Values[5].IsNil())
	assert.Equal(t, luascript.Bool(true), result.Values[6])
	assert.Equal(t, luascript.Bool(true), result.Values[7])
}

func TestHandleMethodPrecedenceOverFields(t *testing.T) {
	indexCalls := 0
	entityType, err := luascript.NewHandleType("Entity", luascript.HandleTypeOptions{
		Methods: map[string]luascript.HostFunc{
			"hp": func(call *luascript.HostCall) ([]luascript.Value, error) {
				entity := call.Receiver().(*testEntity)
				return []luascript.Value{luascript.Int(entity.hp)}, nil
			},
			"heal": func(call *luascript.HostCall) ([]luascript.Value, error) {
				entity := call.Receiver().(*testEntity)
				amount, argErr := call.ArgInt(1)
				if argErr != nil {
					return nil, argErr
				}
				entity.hp += amount
				return []luascript.Value{luascript.Int(entity.hp)}, nil
			},
		},
		Index: func(call *luascript.HostCall, field string) (luascript.Value, error) {
			indexCalls++
			entity := call.Receiver().(*testEntity)
			switch field {
			case "hp":
				// Must never be reached because method "hp" takes precedence.
				return luascript.Int(-999), nil
			case "x":
				return luascript.Int(entity.x), nil
			default:
				return luascript.Nil(), nil
			}
		},
	})
	require.NoError(t, err)

	entity := &testEntity{x: 7, hp: 50}
	chunk, err := luascript.Compile("precedence.lua", []byte(`
		return function(e)
			local hpType = type(e.hp)
			local before = e:hp()
			local after = e:heal(10)
			return hpType, before, after, e.x, e.missing
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	result, err := vm.Call(chunk, luascript.CallOptions{}, entityType.New(entity))
	require.NoError(t, err)
	require.Len(t, result.Values, 5)
	assert.Equal(t, luascript.String("function"), result.Values[0])
	assert.Equal(t, luascript.Int(50), result.Values[1])
	assert.Equal(t, luascript.Int(60), result.Values[2])
	assert.Equal(t, luascript.Int(7), result.Values[3])
	assert.True(t, result.Values[4].IsNil())
	// Index should only have been invoked for "x" and "missing", never for "hp" or "heal".
	assert.Equal(t, 2, indexCalls)
}

func TestHandleIndexNonStringKeysAndReadOnlyNewIndex(t *testing.T) {
	indexCalls := 0
	boxType, err := luascript.NewHandleType("Box", luascript.HandleTypeOptions{
		Index: func(call *luascript.HostCall, field string) (luascript.Value, error) {
			indexCalls++
			if field == "value" {
				return luascript.Int(123), nil
			}
			return luascript.Nil(), nil
		},
	})
	require.NoError(t, err)

	chunk, err := luascript.Compile("nonstring.lua", []byte(`
		return function(b)
			local vInt = b[1]
			local vBool = b[true]
			local vTable = b[{}]
			local vSelf = b[b]
			local vStr = b.value
			local okWrite, errWrite = pcall(function() b.value = 999 end)
			local okNew, errNew = pcall(function() b.other = 1 end)
			local okMeta = pcall(setmetatable, b, {})
			return vInt, vBool, vTable, vSelf, vStr, okWrite, tostring(errWrite), okNew, tostring(errNew), okMeta, getmetatable(b)
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	result, err := vm.Call(chunk, luascript.CallOptions{}, boxType.New("payload"))
	require.NoError(t, err)
	require.Len(t, result.Values, 11)
	assert.True(t, result.Values[0].IsNil())
	assert.True(t, result.Values[1].IsNil())
	assert.True(t, result.Values[2].IsNil())
	assert.True(t, result.Values[3].IsNil())
	assert.Equal(t, luascript.Int(123), result.Values[4])
	assert.Equal(t, luascript.Bool(false), result.Values[5])
	errWrite, _ := result.Values[6].AsString()
	assert.Contains(t, errWrite, "attempt to modify a read-only handle")
	assert.Equal(t, luascript.Bool(false), result.Values[7])
	errNew, _ := result.Values[8].AsString()
	assert.Contains(t, errNew, "attempt to modify a read-only handle")
	assert.Equal(t, luascript.Bool(false), result.Values[9])
	assert.Equal(t, luascript.String("Box"), result.Values[10])
	// Non-string keys must not invoke the Go Index callback.
	assert.Equal(t, 1, indexCalls)
}

func TestHandleIndexErrorsPanicsAndQuotas(t *testing.T) {
	sentinel := errors.New("field lookup failed")
	var retainedCall *luascript.HostCall

	errType, err := luascript.NewHandleType("ErrFieldBox", luascript.HandleTypeOptions{
		Index: func(call *luascript.HostCall, field string) (luascript.Value, error) {
			switch field {
			case "fail":
				return luascript.Nil(), sentinel
			case "explode":
				panic("index kaboom")
			case "burn":
				call.ChargeExecution(500)
				return luascript.Int(1), nil
			case "alloc":
				call.ChargeMemory(1 << 20)
				return luascript.Int(1), nil
			case "retain":
				retainedCall = call
				raw, argErr := call.ArgHandle(0, "ErrFieldBox")
				if argErr != nil {
					return luascript.Nil(), argErr
				}
				return luascript.String(raw.(string)), nil
			default:
				return luascript.Int(1), nil
			}
		},
	})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	t.Run("uncaught error preserves identity and records CallbackErrors", func(t *testing.T) {
		chunk, err := luascript.Compile("idx_uncaught.lua", []byte(`return function(h) return h.fail end`), luascript.CompileOptions{})
		require.NoError(t, err)
		res, err := vm.Call(chunk, luascript.CallOptions{}, errType.New("x"))
		require.ErrorIs(t, err, sentinel)
		require.Len(t, res.CallbackErrors, 1)
		require.ErrorIs(t, res.CallbackErrors[0], sentinel)
	})

	t.Run("pcall-caught error still records CallbackErrors", func(t *testing.T) {
		chunk, err := luascript.Compile("idx_caught.lua", []byte(`return function(h) return pcall(function() return h.fail end) end`), luascript.CompileOptions{})
		require.NoError(t, err)
		res, err := vm.Call(chunk, luascript.CallOptions{}, errType.New("x"))
		require.NoError(t, err)
		assert.Equal(t, luascript.Bool(false), res.First())
		require.Len(t, res.CallbackErrors, 1)
		require.ErrorIs(t, res.CallbackErrors[0], sentinel)
	})

	t.Run("panic inside index is wrapped as PanicError", func(t *testing.T) {
		chunk, err := luascript.Compile("idx_panic.lua", []byte(`return function(h) return h.explode end`), luascript.CompileOptions{})
		require.NoError(t, err)
		_, err = vm.Call(chunk, luascript.CallOptions{}, errType.New("x"))
		var panicErr *luascript.PanicError
		require.ErrorAs(t, err, &panicErr)
		assert.Equal(t, "index kaboom", panicErr.Value)
	})

	t.Run("execution quota exceeded inside index is uncaught by pcall", func(t *testing.T) {
		chunk, err := luascript.Compile("idx_burn.lua", []byte(`return function(h) return pcall(function() return h.burn end) end`), luascript.CompileOptions{})
		require.NoError(t, err)
		boundedVM, err := luascript.NewVM(luascript.VMOptions{
			Limits: luascript.Limits{
				MaxSourceBytes:    1024,
				MaxExecutionUnits: 200,
				MaxMemoryBytes:    1 << 20,
			},
		})
		require.NoError(t, err)
		_, err = boundedVM.Call(chunk, luascript.CallOptions{}, errType.New("x"))
		require.ErrorIs(t, err, luascript.ErrExecutionLimitExceeded)
	})

	t.Run("memory quota exceeded inside index is uncaught by pcall", func(t *testing.T) {
		chunk, err := luascript.Compile("idx_alloc.lua", []byte(`return function(h) return pcall(function() return h.alloc end) end`), luascript.CompileOptions{})
		require.NoError(t, err)
		boundedVM, err := luascript.NewVM(luascript.VMOptions{
			Limits: luascript.Limits{
				MaxSourceBytes:    1024,
				MaxExecutionUnits: 10000,
				MaxMemoryBytes:    64 * 1024,
			},
		})
		require.NoError(t, err)
		_, err = boundedVM.Call(chunk, luascript.CallOptions{}, errType.New("x"))
		require.ErrorIs(t, err, luascript.ErrMemoryLimitExceeded)
	})

	t.Run("ArgHandle works in index callback and retained HostCall ignores late charges", func(t *testing.T) {
		chunk, err := luascript.Compile("idx_retain.lua", []byte(`return function(h) return h.retain end`), luascript.CompileOptions{})
		require.NoError(t, err)
		res, err := vm.Call(chunk, luascript.CallOptions{}, errType.New("ok-value"))
		require.NoError(t, err)
		assert.Equal(t, luascript.String("ok-value"), res.First())
		require.NotNil(t, retainedCall)
		retainedCall.ChargeExecution(1_000_000)
		retainedCall.ChargeMemory(1 << 30)
	})
}

func TestHandleIndexLoopChargingNotCheaperThanTable(t *testing.T) {
	entityType, err := luascript.NewHandleType("Entity", luascript.HandleTypeOptions{
		Index: func(call *luascript.HostCall, field string) (luascript.Value, error) {
			if field == "x" {
				return luascript.Int(1), nil
			}
			return luascript.Nil(), nil
		},
	})
	require.NoError(t, err)

	loopChunk, err := luascript.Compile("loop_read.lua", []byte(`
		return function(obj, n)
			local sum = 0
			for i = 1, n do
				sum = sum + obj.x
			end
			return sum
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.Limits{
			MaxSourceBytes:    1024,
			MaxExecutionUnits: 50_000,
			MaxMemoryBytes:    1 << 20,
		},
	})
	require.NoError(t, err)

	tableVal := luascript.FrozenTable(map[string]luascript.Value{
		"x": luascript.Int(1),
	})
	tableRes, err := vm.Call(loopChunk, luascript.CallOptions{}, tableVal, luascript.Int(100))
	require.NoError(t, err)
	assert.Equal(t, luascript.Int(100), tableRes.First())

	handleRes, err := vm.Call(loopChunk, luascript.CallOptions{}, entityType.New(struct{}{}), luascript.Int(100))
	require.NoError(t, err)
	assert.Equal(t, luascript.Int(100), handleRes.First())

	assert.GreaterOrEqual(t, handleRes.Usage.ExecutionUnits, tableRes.Usage.ExecutionUnits)

	// Looping over handle fields must hit execution limit when budget is tight.
	tightVM, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.Limits{
			MaxSourceBytes:    1024,
			MaxExecutionUnits: 500,
			MaxMemoryBytes:    1 << 20,
		},
	})
	require.NoError(t, err)
	_, err = tightVM.Call(loopChunk, luascript.CallOptions{}, entityType.New(struct{}{}), luascript.Int(1000))
	require.ErrorIs(t, err, luascript.ErrExecutionLimitExceeded)
}

func TestHostCallReceiverNilOutsideHandle(t *testing.T) {
	var nilCall *luascript.HostCall
	assert.Nil(t, nilCall.Receiver())

	var got any = "not-nil"
	fn := luascript.Func("check", func(call *luascript.HostCall) ([]luascript.Value, error) {
		got = call.Receiver()
		return nil, nil
	})
	chunk, err := luascript.Compile("recv_nil.lua", []byte(`return function() check(42) end`), luascript.CompileOptions{})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)
	_, err = vm.Call(chunk, luascript.CallOptions{
		Globals: map[string]luascript.Value{"check": fn},
	})
	require.NoError(t, err)
	assert.Nil(t, got)
}

func marshalContextAsFrozenTable(ctx *testContext) luascript.Value {
	marshalEntity := func(entity *testEntity) luascript.Value {
		if entity == nil {
			return luascript.Nil()
		}
		return luascript.FrozenTable(map[string]luascript.Value{
			"id":       luascript.String(entity.id),
			"x":        luascript.Int(entity.x),
			"y":        luascript.Int(entity.y),
			"hp":       luascript.Int(entity.hp),
			"max_hp":   luascript.Int(entity.maxHP),
			"mana":     luascript.Int(entity.mana),
			"max_mana": luascript.Int(entity.maxMana),
			"level":    luascript.Int(entity.level),
			"armor":    luascript.Int(entity.armor),
			"speed":    luascript.Float(entity.speed),
			"alive":    luascript.Bool(entity.alive),
			"faction":  luascript.String(entity.faction),
			"stance":   luascript.String(entity.stance),
			"name":     luascript.String(entity.name),
			"zone":     luascript.String(entity.zone),
		})
	}
	return luascript.FrozenTable(map[string]luascript.Value{
		"tick":       luascript.Int(ctx.tick),
		"zone":       luascript.String(ctx.zone),
		"difficulty": luascript.Int(ctx.difficulty),
		"distance":   luascript.Int(ctx.distance),
		"has_target": luascript.Bool(ctx.hasTarget),
		"self":       marshalEntity(ctx.self),
		"target":     marshalEntity(ctx.target),
	})
}

func TestHandleContextAllocatesLessThanFrozenTable(t *testing.T) {
	_, contextType := newTestEntityAndContextTypes(t)

	chunk, err := luascript.Compile("ctx_decision.lua", []byte(`
		return function(ctx)
			if ctx.has_target and ctx.self.hp < 30 and ctx.distance <= 5 then
				return "retreat"
			end
			return "hold"
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	ctx := &testContext{
		tick:       100,
		zone:       "crypt",
		difficulty: 2,
		distance:   3,
		hasTarget:  true,
		self: &testEntity{
			id:      "mob-1",
			name:    "Goblin Scout",
			x:       12,
			y:       34,
			hp:      20,
			maxHP:   100,
			mana:    10,
			maxMana: 50,
			level:   5,
			armor:   8,
			speed:   1.25,
			alive:   true,
			faction: "goblins",
			stance:  "aggressive",
			zone:    "crypt",
		},
		target: &testEntity{
			id:      "player-1",
			name:    "Knight",
			x:       15,
			y:       34,
			hp:      95,
			maxHP:   120,
			mana:    40,
			maxMana: 40,
			level:   7,
			armor:   20,
			speed:   1.0,
			alive:   true,
			faction: "alliance",
			stance:  "defensive",
			zone:    "crypt",
		},
	}

	// Warm up both paths once so one-time initialization does not skew counts.
	resTable, err := vm.Call(chunk, luascript.CallOptions{}, marshalContextAsFrozenTable(ctx))
	require.NoError(t, err)
	assert.Equal(t, luascript.String("retreat"), resTable.First())

	resHandle, err := vm.Call(chunk, luascript.CallOptions{}, contextType.New(ctx))
	require.NoError(t, err)
	assert.Equal(t, luascript.String("retreat"), resHandle.First())

	tableAllocs := testing.AllocsPerRun(50, func() {
		_, callErr := vm.Call(chunk, luascript.CallOptions{}, marshalContextAsFrozenTable(ctx))
		if callErr != nil {
			t.Fatal(callErr)
		}
	})
	handleAllocs := testing.AllocsPerRun(50, func() {
		_, callErr := vm.Call(chunk, luascript.CallOptions{}, contextType.New(ctx))
		if callErr != nil {
			t.Fatal(callErr)
		}
	})

	t.Logf("allocs/run: frozen_table=%.1f lazy_handle=%.1f", tableAllocs, handleAllocs)
	assert.Less(t, handleAllocs, tableAllocs, "lazy handle path should allocate less than eager FrozenTable marshaling")
}

func TestHostCallReceiverIgnoresStandaloneFuncAndWrongHandleType(t *testing.T) {
	firstType, err := luascript.NewHandleType("first", luascript.HandleTypeOptions{
		Methods: map[string]luascript.HostFunc{
			"check": func(call *luascript.HostCall) ([]luascript.Value, error) {
				return []luascript.Value{luascript.Bool(call.Receiver() != nil)}, nil
			},
		},
	})
	require.NoError(t, err)

	secondType, err := luascript.NewHandleType("second", luascript.HandleTypeOptions{})
	require.NoError(t, err)

	standaloneFunc := luascript.Func("standalone", func(call *luascript.HostCall) ([]luascript.Value, error) {
		return []luascript.Value{luascript.Bool(call.Receiver() != nil)}, nil
	})

	vm, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	chunk, err := luascript.Compile("receiver.lua", []byte(`
		return function(firstHandle, secondHandle)
			return standalone(firstHandle), firstHandle:check(), firstHandle.check(secondHandle)
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	res, err := vm.Call(chunk, luascript.CallOptions{
		Globals: map[string]luascript.Value{
			"standalone": standaloneFunc,
		},
	}, firstType.New("first-payload"), secondType.New("second-payload"))
	require.NoError(t, err)
	require.Len(t, res.Values, 3)
	assert.Equal(t, luascript.Bool(false), res.Values[0], "standalone Func must not report a handle argument as Receiver")
	assert.Equal(t, luascript.Bool(true), res.Values[1], "handle method invoked on its own handle type must report Receiver")
	assert.Equal(t, luascript.Bool(false), res.Values[2], "handle method invoked with a different handle type must not report Receiver")
}

func TestHandleLazyIndexChargesMethodTableCollisions(t *testing.T) {
	// Populate a method table with enough entries so hash collisions occur, and verify
	// that missing field lookups on the lazy handle cost at least as many execution units
	// as missing lookups on an ordinary table with the exact same keys.
	const methodCount = 64
	methods := make(map[string]luascript.HostFunc, methodCount)
	tableFields := make(map[string]luascript.Value, methodCount)
	for index := range methodCount {
		name := fmt.Sprintf("method_%03d", index)
		methods[name] = func(_ *luascript.HostCall) ([]luascript.Value, error) {
			return []luascript.Value{luascript.Int(int64(index))}, nil
		}
		tableFields[name] = luascript.Int(int64(index))
	}

	handleType, err := luascript.NewHandleType("crowded", luascript.HandleTypeOptions{
		Methods: methods,
		Index: func(_ *luascript.HostCall, _ string) (luascript.Value, error) {
			return luascript.Nil(), nil
		},
	})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	chunk, err := luascript.Compile("collision.lua", []byte(`
		return function(target)
			local count = 0
			for i = 1, 200 do
				if target.missing_key_alpha == nil then count = count + 1 end
				if target.missing_key_beta == nil then count = count + 1 end
				if target.missing_key_gamma == nil then count = count + 1 end
			end
			return count
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	tableRes, err := vm.Call(chunk, luascript.CallOptions{}, luascript.FrozenTable(tableFields))
	require.NoError(t, err)
	assert.Equal(t, luascript.Int(600), tableRes.First())

	handleRes, err := vm.Call(chunk, luascript.CallOptions{}, handleType.New("crowded"))
	require.NoError(t, err)
	assert.Equal(t, luascript.Int(600), handleRes.First())

	assert.GreaterOrEqual(t, handleRes.Usage.ExecutionUnits, tableRes.Usage.ExecutionUnits,
		"lazy handle lookup must charge at least as many execution units as an equivalent table lookup")
}

func TestHandleLazyIndexErrorInCoroutineDoesNotLeakToOuterError(t *testing.T) {
	sentinel := errors.New("lazy lookup failed")
	handleType, err := luascript.NewHandleType("fallible", luascript.HandleTypeOptions{
		Index: func(_ *luascript.HostCall, field string) (luascript.Value, error) {
			if field == "fail" {
				return luascript.Nil(), sentinel
			}
			return luascript.Nil(), nil
		},
	})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	chunk, err := luascript.Compile("coroutine_leak.lua", []byte(`
		return function(handle)
			local ok = coroutine.resume(coroutine.create(function()
				return handle.fail
			end))
			assert(not ok)
			error("outer failure", 0)
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	_, err = vm.Call(chunk, luascript.CallOptions{}, handleType.New("payload"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "outer failure")
	assert.NotErrorIs(t, err, sentinel, "caught coroutine lookup error must not become the cause of a later outer error")
}

func TestCoroutineWrapPreservesGoErrorIdentity(t *testing.T) {
	funcSentinel := errors.New("host func sentinel")
	indexSentinel := errors.New("lazy index sentinel")

	handleType, err := luascript.NewHandleType("fallible", luascript.HandleTypeOptions{
		Index: func(_ *luascript.HostCall, field string) (luascript.Value, error) {
			if field == "fail" {
				return luascript.Nil(), indexSentinel
			}
			return luascript.Nil(), nil
		},
	})
	require.NoError(t, err)

	failingFunc := luascript.Func("fail", func(_ *luascript.HostCall) ([]luascript.Value, error) {
		return nil, funcSentinel
	})

	vm, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	funcChunk, err := luascript.Compile("wrap_func.lua", []byte(`
		return function(fn)
			local run = coroutine.wrap(function()
				return fn()
			end)
			return run()
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	_, err = vm.Call(funcChunk, luascript.CallOptions{}, failingFunc)
	require.ErrorIs(t, err, funcSentinel, "uncaught HostFunc error escaping coroutine.wrap must preserve Go error identity")

	indexChunk, err := luascript.Compile("wrap_index.lua", []byte(`
		return function(handle)
			local run = coroutine.wrap(function()
				return handle.fail
			end)
			return run()
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	_, err = vm.Call(indexChunk, luascript.CallOptions{}, handleType.New("payload"))
	require.ErrorIs(t, err, indexSentinel, "uncaught lazy index error escaping coroutine.wrap must preserve Go error identity")

	caughtWrapChunk, err := luascript.Compile("pcall_wrap.lua", []byte(`
		return function(handle)
			local run = coroutine.wrap(function()
				return handle.fail
			end)
			local ok = pcall(run)
			assert(not ok)
			error("outer failure", 0)
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	_, err = vm.Call(caughtWrapChunk, luascript.CallOptions{}, handleType.New("payload"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "outer failure")
	require.NotErrorIs(t, err, indexSentinel, "pcall-caught coroutine.wrap error must not leak into a later outer error")

	coroutineCloseChunk, err := luascript.Compile("coroutine_close.lua", []byte(`
		return function(handle)
			local co = coroutine.create(function()
				local resource <close> = setmetatable({}, {
					__close = function()
						return handle.fail
					end,
				})
				coroutine.yield()
			end)
			assert(coroutine.resume(co))
			assert(coroutine.close(co) == false)
			error("outer failure", 0)
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	_, err = vm.Call(coroutineCloseChunk, luascript.CallOptions{}, handleType.New("payload"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "outer failure")
	require.NotErrorIs(t, err, indexSentinel, "coroutine.close-caught lazy index error must not leak into a later outer error")

	wrapCloseChunk, err := luascript.Compile("wrap_close.lua", []byte(`
		return function(handle)
			local run = coroutine.wrap(function()
				local resource <close> = setmetatable({}, {
					__close = function()
						return handle.fail
					end,
				})
				error("body failed", 0)
			end)
			return run()
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	_, err = vm.Call(wrapCloseChunk, luascript.CallOptions{}, handleType.New("payload"))
	require.ErrorIs(t, err, indexSentinel, "uncaught lazy index error raised during coroutine.wrap <close> unwinding must preserve Go error identity")
}

func TestHandleLazyIndexChargesMatchHostFuncAgainstCollidingFrozenTable(t *testing.T) {
	fieldNames := []string{
		"id", "name", "x", "y", "hp", "maxHP", "mana", "maxMana",
		"level", "armor", "speed", "alive", "faction", "stance", "zone", "power",
	}
	tableFields := make(map[string]luascript.Value, len(fieldNames))
	for _, name := range fieldNames {
		tableFields[name] = luascript.Int(1)
	}

	handleType, err := luascript.NewHandleType("entity", luascript.HandleTypeOptions{
		Index: func(_ *luascript.HostCall, field string) (luascript.Value, error) {
			if field == "faction" {
				return luascript.Int(1), nil
			}
			return luascript.Nil(), nil
		},
	})
	require.NoError(t, err)

	vm, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	chunk, err := luascript.Compile("colliding_fields.lua", []byte(`
		return function(target, iterations)
			local key = "faction"
			local sum = 0
			for i = 1, iterations do
				sum = sum + target[key]
			end
			return sum
		end
	`), luascript.CompileOptions{})
	require.NoError(t, err)

	table200, err := vm.Call(chunk, luascript.CallOptions{}, luascript.FrozenTable(tableFields), luascript.Int(200))
	require.NoError(t, err)
	table400, err := vm.Call(chunk, luascript.CallOptions{}, luascript.FrozenTable(tableFields), luascript.Int(400))
	require.NoError(t, err)
	assert.Equal(t, luascript.Int(400), table400.First())

	handle200, err := vm.Call(chunk, luascript.CallOptions{}, handleType.New("entity"), luascript.Int(200))
	require.NoError(t, err)
	handle400, err := vm.Call(chunk, luascript.CallOptions{}, handleType.New("entity"), luascript.Int(400))
	require.NoError(t, err)
	assert.Equal(t, luascript.Int(400), handle400.First())

	tableLoopUnits := table400.Usage.ExecutionUnits - table200.Usage.ExecutionUnits
	handleLoopUnits := handle400.Usage.ExecutionUnits - handle200.Usage.ExecutionUnits
	assert.GreaterOrEqual(t, handleLoopUnits, tableLoopUnits,
		"repeated lazy field reads must charge at least as many execution units per iteration as an equivalent FrozenTable")
}
