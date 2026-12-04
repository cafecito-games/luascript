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
