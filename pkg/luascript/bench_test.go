package luascript_test

import (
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
