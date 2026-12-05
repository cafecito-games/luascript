package luascript_test

import (
	"errors"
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
	mobType, err := luascript.NewHandleType("Mob", map[string]luascript.HostFunc{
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
	})
	require.NoError(t, err)
	return mobType
}

func TestHandleTypeValidation(t *testing.T) {
	_, err := luascript.NewHandleType("", nil)
	require.Error(t, err)

	_, err = luascript.NewHandleType("Mob", map[string]luascript.HostFunc{
		"": func(*luascript.HostCall) ([]luascript.Value, error) { return nil, nil },
	})
	require.Error(t, err)

	_, err = luascript.NewHandleType("Mob", map[string]luascript.HostFunc{
		"hp": nil,
	})
	require.Error(t, err)

	mobType, err := luascript.NewHandleType("Mob", nil)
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
		heavyType, err := luascript.NewHandleType("Heavy", map[string]luascript.HostFunc{
			"burn": func(call *luascript.HostCall) ([]luascript.Value, error) {
				call.ChargeExecution(500)
				return nil, nil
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
		heavyType, err := luascript.NewHandleType("Heavy", map[string]luascript.HostFunc{
			"alloc": func(call *luascript.HostCall) ([]luascript.Value, error) {
				call.ChargeMemory(1 << 20)
				return nil, nil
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
	otherType, err := luascript.NewHandleType("OtherMob", nil)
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
	tileType, err := luascript.NewHandleType("Tile", nil)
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

	sliceType, err := luascript.NewHandleType("SliceBox", map[string]luascript.HostFunc{
		"len": func(call *luascript.HostCall) ([]luascript.Value, error) {
			raw, err := call.ArgHandle(0, "SliceBox")
			if err != nil {
				return nil, err
			}
			return []luascript.Value{luascript.Int(int64(len(raw.([]int))))}, nil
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
	errType, err := luascript.NewHandleType("ErrBox", map[string]luascript.HostFunc{
		"fail": func(*luascript.HostCall) ([]luascript.Value, error) {
			return nil, sentinel
		},
		"explode": func(*luascript.HostCall) ([]luascript.Value, error) {
			panic("kaboom")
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
