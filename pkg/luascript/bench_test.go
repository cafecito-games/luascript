package luascript_test

import (
	"fmt"
	"testing"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

func Benchmark100ScriptedMobsTick(b *testing.B) {
	retreatChunk, err := luascript.Compile("lua:retreat-low-hp", []byte(retreatLeafSource), luascript.CompileOptions{})
	if err != nil {
		b.Fatal(err)
	}
	castChunk, err := luascript.Compile("lua:cast-or-attack", []byte(castOrAttackLeafSource), luascript.CompileOptions{})
	if err != nil {
		b.Fatal(err)
	}

	instance, err := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
	if err != nil {
		b.Fatal(err)
	}

	retreatArgs := luascript.FrozenTable(map[string]luascript.Value{
		"retreat_hp":       luascript.Int(30),
		"desired_distance": luascript.Int(6),
	})
	castArgs := luascript.FrozenTable(map[string]luascript.Value{
		"spell_slot": luascript.Int(2),
	})

	b.ResetTimer()
	for range b.N {
		for mobIndex := range 100 {
			var staged bool
			ctxVal := luascript.FrozenTable(map[string]luascript.Value{
				"self_hp":    luascript.Int(int64(20 + (mobIndex % 40))),
				"distance":   luascript.Int(int64(1 + (mobIndex % 6))),
				"has_target": luascript.Bool(true),
				"tick":       luascript.Int(100),
				"attack": luascript.Func("attack", func(call *luascript.HostCall) ([]luascript.Value, error) {
					call.ChargeExecution(10)
					if staged {
						return []luascript.Value{luascript.Bool(false)}, nil
					}
					staged = true
					return []luascript.Value{luascript.Bool(true)}, nil
				}),
				"chase": luascript.Func("chase", func(call *luascript.HostCall) ([]luascript.Value, error) {
					call.ChargeExecution(10)
					if staged {
						return []luascript.Value{luascript.Bool(false)}, nil
					}
					staged = true
					return []luascript.Value{luascript.Bool(true)}, nil
				}),
				"retreat": luascript.Func("retreat", func(call *luascript.HostCall) ([]luascript.Value, error) {
					call.ChargeExecution(10)
					if staged {
						return []luascript.Value{luascript.Bool(false)}, nil
					}
					staged = true
					return []luascript.Value{luascript.Bool(true)}, nil
				}),
				"cast": luascript.Func("cast", func(call *luascript.HostCall) ([]luascript.Value, error) {
					call.ChargeExecution(10)
					slot, argErr := call.ArgInt(0)
					if argErr != nil || slot != 2 || staged {
						return []luascript.Value{luascript.Bool(false)}, nil
					}
					staged = true
					return []luascript.Value{luascript.Bool(true)}, nil
				}),
			})

			chunk := retreatChunk
			args := retreatArgs
			if mobIndex%2 == 1 {
				chunk = castChunk
				args = castArgs
			}

			if _, callErr := instance.Call(chunk, luascript.CallOptions{}, ctxVal, args); callErr != nil {
				b.Fatalf("mob %d failed: %v", mobIndex, callErr)
			}
		}
	}
}

func BenchmarkContextMarshaling(b *testing.B) {
	chunk, err := luascript.Compile("ctx_decision.lua", []byte(`
		return function(ctx)
			if ctx.has_target and ctx.self.hp < 30 and ctx.distance <= 5 then
				return "retreat"
			end
			return "hold"
		end
	`), luascript.CompileOptions{})
	if err != nil {
		b.Fatal(err)
	}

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
	if err != nil {
		b.Fatal(err)
	}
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
	if err != nil {
		b.Fatal(err)
	}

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

	b.Run("FrozenTable", func(b *testing.B) {
		instance, vmErr := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
		if vmErr != nil {
			b.Fatal(vmErr)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			if _, callErr := instance.Call(chunk, luascript.CallOptions{}, marshalContextAsFrozenTable(ctx)); callErr != nil {
				b.Fatal(callErr)
			}
		}
	})

	b.Run("LazyHandle", func(b *testing.B) {
		instance, vmErr := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
		if vmErr != nil {
			b.Fatal(vmErr)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			if _, callErr := instance.Call(chunk, luascript.CallOptions{}, contextType.New(ctx)); callErr != nil {
				b.Fatal(callErr)
			}
		}
	})
}

func BenchmarkHostCallsFlatAllocs(b *testing.B) {
	chunk, err := luascript.Compile("host_calls_loop.lua", []byte(`
		return function(count, ping, handle)
			local total = 0
			for i = 1, count do
				total = total + ping(i, i + 1) + handle.value
			end
			return total
		end
	`), luascript.CompileOptions{})
	if err != nil {
		b.Fatal(err)
	}

	handleType, err := luascript.NewHandleType("Counter", luascript.HandleTypeOptions{
		Index: func(call *luascript.HostCall, field string) (luascript.Value, error) {
			if field == "value" {
				return luascript.Int(call.Receiver().(int64)), nil
			}
			return luascript.Nil(), nil
		},
	})
	if err != nil {
		b.Fatal(err)
	}

	var oneResult [1]luascript.Value
	pingFunc := luascript.Func("ping", func(call *luascript.HostCall) ([]luascript.Value, error) {
		left, err := call.ArgInt(0)
		if err != nil {
			return nil, err
		}
		right, err := call.ArgInt(1)
		if err != nil {
			return nil, err
		}
		oneResult[0] = luascript.Int(left + right)
		return oneResult[:], nil
	})
	handleVal := handleType.New(int64(7))

	for _, testCase := range []struct {
		name  string
		count int64
	}{
		{name: "1_call", count: 1},
		{name: "10_calls", count: 10},
		{name: "100_calls", count: 100},
	} {
		b.Run(testCase.name, func(b *testing.B) {
			instance, vmErr := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
			if vmErr != nil {
				b.Fatal(vmErr)
			}
			// Warm up once so the reusable argument arena is allocated before measuring.
			if _, callErr := instance.Call(chunk, luascript.CallOptions{}, luascript.Int(testCase.count), pingFunc, handleVal); callErr != nil {
				b.Fatal(callErr)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				if _, callErr := instance.Call(chunk, luascript.CallOptions{}, luascript.Int(testCase.count), pingFunc, handleVal); callErr != nil {
					b.Fatal(callErr)
				}
			}
		})
	}
}

type benchLeafContext struct {
	hp        int64
	maxHP     int64
	hasTarget bool
	distance  int64
	tick      int64
	hostCalls int
}

const benchLeafTableSource = `
	return function(ctx, blackboard, callbacks, args, debugFlag)
		if not ctx.has_target then
			return "failure"
		end
		local hp = ctx.hp
		local maxHP = ctx.max_hp
		local distance = ctx.distance
		local tick = ctx.tick
		if hp <= args.retreat_hp and maxHP > 0 and distance < args.desired_distance then
			callbacks.move_away(args.desired_distance)
			callbacks.log_action(tick)
			return "running"
		end
		if distance > args.melee_range then
			callbacks.move_closer(args.melee_range)
			callbacks.log_action(tick)
			return "running"
		end
		return "success"
	end
`

const benchLeafHandleMethodSource = `
	return function(ctx, blackboard, actions, args, debugFlag)
		if not ctx.has_target then
			return "failure"
		end
		local hp = ctx.hp
		local maxHP = ctx.max_hp
		local distance = ctx.distance
		local tick = ctx.tick
		if hp <= args.retreat_hp and maxHP > 0 and distance < args.desired_distance then
			actions:move_away(args.desired_distance)
			actions:log_action(tick)
			return "running"
		end
		if distance > args.melee_range then
			actions:move_closer(args.melee_range)
			actions:log_action(tick)
			return "running"
		end
		return "success"
	end
`

func buildBenchCallbackTable(hostCalls *int) luascript.Value {
	fields := make(map[string]luascript.Value, 30)
	fields["move_away"] = luascript.Func("move_away", func(_ *luascript.HostCall) ([]luascript.Value, error) {
		*hostCalls++
		return []luascript.Value{luascript.Bool(true)}, nil
	})
	fields["move_closer"] = luascript.Func("move_closer", func(_ *luascript.HostCall) ([]luascript.Value, error) {
		*hostCalls++
		return []luascript.Value{luascript.Bool(true)}, nil
	})
	fields["log_action"] = luascript.Func("log_action", func(_ *luascript.HostCall) ([]luascript.Value, error) {
		*hostCalls++
		return []luascript.Value{luascript.Bool(true)}, nil
	})
	for index := range 27 {
		name := fmt.Sprintf("action_%02d", index)
		fields[name] = luascript.Func(name, func(_ *luascript.HostCall) ([]luascript.Value, error) {
			*hostCalls++
			return []luascript.Value{luascript.Bool(true)}, nil
		})
	}
	return luascript.FrozenTable(fields)
}

func buildBenchActionHandleType(b *testing.B) *luascript.HandleType {
	b.Helper()
	methods := make(map[string]luascript.HostFunc, 30)
	increment := func(call *luascript.HostCall) ([]luascript.Value, error) {
		state := call.Receiver().(*benchLeafContext)
		state.hostCalls++
		return []luascript.Value{luascript.Bool(true)}, nil
	}
	methods["move_away"] = increment
	methods["move_closer"] = increment
	methods["log_action"] = increment
	for index := range 27 {
		methods[fmt.Sprintf("action_%02d", index)] = increment
	}
	actionType, err := luascript.NewHandleType("Actions", luascript.HandleTypeOptions{
		Methods: methods,
	})
	if err != nil {
		b.Fatal(err)
	}
	return actionType
}

func BenchmarkUzirLeafTickShape(b *testing.B) {
	tableChunk, err := luascript.Compile("lua:retreat", []byte(benchLeafTableSource), luascript.CompileOptions{})
	if err != nil {
		b.Fatal(err)
	}
	methodChunk, err := luascript.Compile("lua:retreat", []byte(benchLeafHandleMethodSource), luascript.CompileOptions{})
	if err != nil {
		b.Fatal(err)
	}

	contextHandleType, err := luascript.NewHandleType("Context", luascript.HandleTypeOptions{
		Index: func(call *luascript.HostCall, field string) (luascript.Value, error) {
			state := call.Receiver().(*benchLeafContext)
			switch field {
			case "hp":
				return luascript.Int(state.hp), nil
			case "max_hp":
				return luascript.Int(state.maxHP), nil
			case "has_target":
				return luascript.Bool(state.hasTarget), nil
			case "distance":
				return luascript.Int(state.distance), nil
			case "tick":
				return luascript.Int(state.tick), nil
			default:
				return luascript.Nil(), nil
			}
		},
	})
	if err != nil {
		b.Fatal(err)
	}
	blackboardHandleType, err := luascript.NewHandleType("Blackboard", luascript.HandleTypeOptions{
		Index: func(_ *luascript.HostCall, _ string) (luascript.Value, error) {
			return luascript.Nil(), nil
		},
	})
	if err != nil {
		b.Fatal(err)
	}
	actionHandleType := buildBenchActionHandleType(b)

	args := luascript.FrozenTable(map[string]luascript.Value{
		"retreat_hp":       luascript.Int(30),
		"desired_distance": luascript.Int(6),
		"melee_range":      luascript.Int(1),
	})
	tickLimits := luascript.Limits{
		MaxSourceBytes:    16 * 1024,
		MaxExecutionUnits: 100_000,
		MaxMemoryBytes:    128 * 1024,
	}
	state := &benchLeafContext{
		hp:        80,
		maxHP:     100,
		hasTarget: true,
		distance:  3,
		tick:      42,
	}

	b.Run("Unpinned", func(b *testing.B) {
		instance, vmErr := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
		if vmErr != nil {
			b.Fatal(vmErr)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			hostCalls := 0
			callbacks := buildBenchCallbackTable(&hostCalls)
			if resetErr := instance.Reset(tickLimits); resetErr != nil {
				b.Fatal(resetErr)
			}
			if _, callErr := instance.Call(tableChunk, luascript.CallOptions{},
				contextHandleType.New(state), blackboardHandleType.New(state),
				callbacks, args, luascript.Bool(false),
			); callErr != nil {
				b.Fatal(callErr)
			}
		}
	})

	b.Run("PinnedTable", func(b *testing.B) {
		instance, vmErr := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
		if vmErr != nil {
			b.Fatal(vmErr)
		}
		hostCalls := 0
		pinnedCallbacks, pinErr := instance.Pin(buildBenchCallbackTable(&hostCalls))
		if pinErr != nil {
			b.Fatal(pinErr)
		}
		pinnedArgs, pinErr := instance.Pin(args)
		if pinErr != nil {
			b.Fatal(pinErr)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			hostCalls = 0
			if resetErr := instance.Reset(tickLimits); resetErr != nil {
				b.Fatal(resetErr)
			}
			if _, callErr := instance.Call(tableChunk, luascript.CallOptions{},
				contextHandleType.New(state), blackboardHandleType.New(state),
				pinnedCallbacks, pinnedArgs, luascript.Bool(false),
			); callErr != nil {
				b.Fatal(callErr)
			}
		}
	})

	b.Run("PinnedHandleMethods", func(b *testing.B) {
		instance, vmErr := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
		if vmErr != nil {
			b.Fatal(vmErr)
		}
		if _, pinErr := instance.Pin(contextHandleType.New(nil)); pinErr != nil {
			b.Fatal(pinErr)
		}
		if _, pinErr := instance.Pin(blackboardHandleType.New(nil)); pinErr != nil {
			b.Fatal(pinErr)
		}
		if _, pinErr := instance.Pin(actionHandleType.New(nil)); pinErr != nil {
			b.Fatal(pinErr)
		}
		pinnedArgs, pinErr := instance.Pin(args)
		if pinErr != nil {
			b.Fatal(pinErr)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			state.hostCalls = 0
			if resetErr := instance.Reset(tickLimits); resetErr != nil {
				b.Fatal(resetErr)
			}
			if _, callErr := instance.Call(methodChunk, luascript.CallOptions{},
				contextHandleType.New(state), blackboardHandleType.New(state),
				actionHandleType.New(state), pinnedArgs, luascript.Bool(false),
			); callErr != nil {
				b.Fatal(callErr)
			}
		}
	})

	b.Run("PinnedHandleMethodsPooled", func(b *testing.B) {
		instance, vmErr := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
		if vmErr != nil {
			b.Fatal(vmErr)
		}
		if _, pinErr := instance.Pin(contextHandleType.New(nil)); pinErr != nil {
			b.Fatal(pinErr)
		}
		if _, pinErr := instance.Pin(blackboardHandleType.New(nil)); pinErr != nil {
			b.Fatal(pinErr)
		}
		if _, pinErr := instance.Pin(actionHandleType.New(nil)); pinErr != nil {
			b.Fatal(pinErr)
		}
		pinnedArgs, pinErr := instance.Pin(args)
		if pinErr != nil {
			b.Fatal(pinErr)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			state.hostCalls = 0
			if resetErr := instance.Reset(tickLimits); resetErr != nil {
				b.Fatal(resetErr)
			}
			if _, callErr := instance.Call(methodChunk, luascript.CallOptions{},
				instance.NewHandle(contextHandleType, state), instance.NewHandle(blackboardHandleType, state),
				instance.NewHandle(actionHandleType, state), pinnedArgs, luascript.Bool(false),
			); callErr != nil {
				b.Fatal(callErr)
			}
		}
	})
}

func BenchmarkVMCallOverhead(b *testing.B) {
	zeroGlobalChunk, err := luascript.Compile("trivial_zero_global.lua", []byte(`
		return function(ctx, args)
			if ctx.hp < args.threshold then
				return "low"
			end
			return "ok"
		end
	`), luascript.CompileOptions{})
	if err != nil {
		b.Fatal(err)
	}
	mathGlobalChunk, err := luascript.Compile("global_math_abs.lua", []byte(`
		return function(ctx, args)
			if math.abs(ctx.hp - args.threshold) > 10 then
				return "far"
			end
			return "near"
		end
	`), luascript.CompileOptions{})
	if err != nil {
		b.Fatal(err)
	}
	pairsGlobalChunk, err := luascript.Compile("global_pairs.lua", []byte(`
		return function(ctx, args)
			local sum = ctx.hp
			for _, value in pairs(args) do
				sum = sum + value
			end
			return sum
		end
	`), luascript.CompileOptions{})
	if err != nil {
		b.Fatal(err)
	}

	contextHandleType, err := luascript.NewHandleType("BenchCtx", luascript.HandleTypeOptions{
		Index: func(call *luascript.HostCall, field string) (luascript.Value, error) {
			if field == "hp" {
				return luascript.Int(call.Receiver().(*benchLeafContext).hp), nil
			}
			return luascript.Nil(), nil
		},
	})
	if err != nil {
		b.Fatal(err)
	}

	argsTable := luascript.FrozenTable(map[string]luascript.Value{
		"threshold": luascript.Int(50),
		"bonus":     luascript.Int(5),
	})
	state := &benchLeafContext{hp: 80}

	setupVM := func(b *testing.B) (*luascript.VM, luascript.PinnedValue) {
		b.Helper()
		instance, vmErr := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
		if vmErr != nil {
			b.Fatal(vmErr)
		}
		if _, pinErr := instance.Pin(contextHandleType.New(nil)); pinErr != nil {
			b.Fatal(pinErr)
		}
		pinnedArgs, pinErr := instance.Pin(argsTable)
		if pinErr != nil {
			b.Fatal(pinErr)
		}
		return instance, pinnedArgs
	}

	for _, testCase := range []struct {
		name  string
		chunk *luascript.Chunk
	}{
		{name: "ZeroGlobal", chunk: zeroGlobalChunk},
		{name: "GlobalMathAbs", chunk: mathGlobalChunk},
		{name: "GlobalPairs", chunk: pairsGlobalChunk},
	} {
		b.Run(testCase.name, func(b *testing.B) {
			instance, pinnedArgs := setupVM(b)
			var argumentBuffer [2]luascript.Value
			argumentBuffer[1] = pinnedArgs
			// Warm up pooled runtime structures.
			argumentBuffer[0] = instance.NewHandle(contextHandleType, state)
			if _, callErr := instance.Call(testCase.chunk, luascript.CallOptions{}, argumentBuffer[:]...); callErr != nil {
				b.Fatal(callErr)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				argumentBuffer[0] = instance.NewHandle(contextHandleType, state)
				if _, callErr := instance.Call(testCase.chunk, luascript.CallOptions{}, argumentBuffer[:]...); callErr != nil {
					b.Fatal(callErr)
				}
			}
		})

		b.Run(testCase.name+"ResultBuffer", func(b *testing.B) {
			instance, pinnedArgs := setupVM(b)
			var argumentBuffer [2]luascript.Value
			var resultBuffer [1]luascript.Value
			argumentBuffer[1] = pinnedArgs
			// Warm up pooled runtime structures.
			argumentBuffer[0] = instance.NewHandle(contextHandleType, state)
			if _, callErr := instance.Call(testCase.chunk, luascript.CallOptions{ResultBuffer: resultBuffer[:0]}, argumentBuffer[:]...); callErr != nil {
				b.Fatal(callErr)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				argumentBuffer[0] = instance.NewHandle(contextHandleType, state)
				if _, callErr := instance.Call(testCase.chunk, luascript.CallOptions{ResultBuffer: resultBuffer[:0]}, argumentBuffer[:]...); callErr != nil {
					b.Fatal(callErr)
				}
			}
		})
	}
}

func BenchmarkVMCallPinnedFloor(b *testing.B) {
	zeroGlobalChunk, err := luascript.Compile("pinned_floor_zero_global.lua", []byte(`
		return function(ctx, args)
			if ctx.hp < args.threshold then
				return "low"
			end
			return "ok"
		end
	`), luascript.CompileOptions{})
	if err != nil {
		b.Fatal(err)
	}
	globalChunk, err := luascript.Compile("pinned_floor_global.lua", []byte(`
		return function(ctx, args)
			if math.abs(ctx.hp - args.threshold) > 10 then
				return "far"
			end
			return "near"
		end
	`), luascript.CompileOptions{})
	if err != nil {
		b.Fatal(err)
	}

	ctxTable := luascript.FrozenTable(map[string]luascript.Value{
		"hp": luascript.Int(80),
	})
	argsTable := luascript.FrozenTable(map[string]luascript.Value{
		"threshold": luascript.Int(50),
	})

	for _, testCase := range []struct {
		name  string
		chunk *luascript.Chunk
	}{
		{name: "ZeroGlobal", chunk: zeroGlobalChunk},
		{name: "GlobalMathAbs", chunk: globalChunk},
	} {
		b.Run(testCase.name, func(b *testing.B) {
			instance, vmErr := luascript.NewVM(luascript.VMOptions{
				Limits:            luascript.DefaultLimits(),
				UncheckedBytecode: true,
			})
			if vmErr != nil {
				b.Fatal(vmErr)
			}
			pinnedCtx, pinErr := instance.Pin(ctxTable)
			if pinErr != nil {
				b.Fatal(pinErr)
			}
			pinnedArgs, pinErr := instance.Pin(argsTable)
			if pinErr != nil {
				b.Fatal(pinErr)
			}
			var argumentBuffer [2]luascript.Value
			argumentBuffer[0] = pinnedCtx
			argumentBuffer[1] = pinnedArgs
			var resultBuffer [1]luascript.Value
			if _, callErr := instance.Call(testCase.chunk, luascript.CallOptions{ResultBuffer: resultBuffer[:0]}, argumentBuffer[:]...); callErr != nil {
				b.Fatal(callErr)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				if _, callErr := instance.Call(testCase.chunk, luascript.CallOptions{ResultBuffer: resultBuffer[:0]}, argumentBuffer[:]...); callErr != nil {
					b.Fatal(callErr)
				}
			}
		})

		b.Run(testCase.name+"Call1", func(b *testing.B) {
			instance, vmErr := luascript.NewVM(luascript.VMOptions{
				Limits:            luascript.DefaultLimits(),
				UncheckedBytecode: true,
			})
			if vmErr != nil {
				b.Fatal(vmErr)
			}
			pinnedCtx, pinErr := instance.Pin(ctxTable)
			if pinErr != nil {
				b.Fatal(pinErr)
			}
			pinnedArgs, pinErr := instance.Pin(argsTable)
			if pinErr != nil {
				b.Fatal(pinErr)
			}
			var argumentBuffer [2]luascript.Value
			argumentBuffer[0] = pinnedCtx
			argumentBuffer[1] = pinnedArgs
			if _, callErr := instance.Call1(testCase.chunk, luascript.CallOptions{}, argumentBuffer[:]...); callErr != nil {
				b.Fatal(callErr)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				if _, callErr := instance.Call1(testCase.chunk, luascript.CallOptions{}, argumentBuffer[:]...); callErr != nil {
					b.Fatal(callErr)
				}
			}
		})
	}
}

func BenchmarkHandleFieldAccessZeroAllocs(b *testing.B) {
	entityType, err := luascript.NewHandleType("Entity", luascript.HandleTypeOptions{
		Index: func(call *luascript.HostCall, field string) (luascript.Value, error) {
			entity := call.Receiver().(*testEntity)
			switch field {
			case "hp":
				return luascript.Int(entity.hp), nil
			case "max_hp":
				return luascript.Int(entity.maxHP), nil
			default:
				return luascript.Nil(), nil
			}
		},
	})
	if err != nil {
		b.Fatal(err)
	}
	contextType, err := luascript.NewHandleType("Context", luascript.HandleTypeOptions{
		Index: func(call *luascript.HostCall, field string) (luascript.Value, error) {
			ctx := call.Receiver().(*testContext)
			switch field {
			case "has_target":
				return luascript.Bool(ctx.hasTarget), nil
			case "distance":
				return luascript.Int(ctx.distance), nil
			case "self":
				return call.NewHandle(entityType, ctx.self), nil
			default:
				return luascript.Nil(), nil
			}
		},
	})
	if err != nil {
		b.Fatal(err)
	}

	ctx := &testContext{
		distance:  3,
		hasTarget: true,
		self: &testEntity{
			hp:    20,
			maxHP: 100,
		},
	}

	fieldChunk, err := luascript.Compile("handle_fields_zero_alloc.lua", []byte(`
		return function(ctx)
			if ctx.has_target and ctx.self.hp < 30 and ctx.distance <= 5 then
				return "retreat"
			end
			return "hold"
		end
	`), luascript.CompileOptions{})
	if err != nil {
		b.Fatal(err)
	}

	hostCallChunk, err := luascript.Compile("handle_and_hostcall_zero_alloc.lua", []byte(`
		return function(ctx, score)
			return score(ctx.self.hp, ctx.distance)
		end
	`), luascript.CompileOptions{})
	if err != nil {
		b.Fatal(err)
	}

	var oneResult [1]luascript.Value
	scoreFunc := luascript.Func("score", func(call *luascript.HostCall) ([]luascript.Value, error) {
		hp, argErr := call.ArgInt(0)
		if argErr != nil {
			return nil, argErr
		}
		dist, argErr := call.ArgInt(1)
		if argErr != nil {
			return nil, argErr
		}
		oneResult[0] = luascript.Int(hp - dist)
		return oneResult[:], nil
	})

	b.Run("HandleFields", func(b *testing.B) {
		instance, vmErr := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
		if vmErr != nil {
			b.Fatal(vmErr)
		}
		var argBuf [1]luascript.Value
		var resBuf [1]luascript.Value
		argBuf[0] = instance.NewHandle(contextType, ctx)
		if _, callErr := instance.Call(fieldChunk, luascript.CallOptions{ResultBuffer: resBuf[:0]}, argBuf[:]...); callErr != nil {
			b.Fatal(callErr)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			argBuf[0] = instance.NewHandle(contextType, ctx)
			if _, callErr := instance.Call(fieldChunk, luascript.CallOptions{ResultBuffer: resBuf[:0]}, argBuf[:]...); callErr != nil {
				b.Fatal(callErr)
			}
		}
	})

	b.Run("HandleAndHostFunc", func(b *testing.B) {
		instance, vmErr := luascript.NewVM(luascript.VMOptions{Limits: luascript.DefaultLimits()})
		if vmErr != nil {
			b.Fatal(vmErr)
		}
		pinnedScore, pinErr := instance.Pin(scoreFunc)
		if pinErr != nil {
			b.Fatal(pinErr)
		}
		var argBuf [2]luascript.Value
		var resBuf [1]luascript.Value
		argBuf[0] = instance.NewHandle(contextType, ctx)
		argBuf[1] = pinnedScore
		if _, callErr := instance.Call(hostCallChunk, luascript.CallOptions{ResultBuffer: resBuf[:0]}, argBuf[:]...); callErr != nil {
			b.Fatal(callErr)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			argBuf[0] = instance.NewHandle(contextType, ctx)
			argBuf[1] = pinnedScore
			if _, callErr := instance.Call(hostCallChunk, luascript.CallOptions{ResultBuffer: resBuf[:0]}, argBuf[:]...); callErr != nil {
				b.Fatal(callErr)
			}
		}
	})
}
