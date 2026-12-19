package luascript_test

import (
	"testing"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

// BenchmarkMobEmbedding keeps per-mob state fresh in all four cases.
func BenchmarkMobEmbedding(b *testing.B) {
	for _, mode := range []struct {
		name       string
		pin, first bool
	}{
		{"Call", false, false}, {"Call1", false, true}, {"PinnedCall", true, false}, {"PinnedCall1", true, true},
	} {
		b.Run(mode.name, func(b *testing.B) {
			frame := mobFrame(b, mode.pin, mode.first)
			b.ReportAllocs()
			for b.Loop() {
				frame(100)
			}
		})
	}
}

func mobFrame(b testing.TB, pin, first bool) func(int) {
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

	if pin {
		retreatArgs, err = instance.Pin(retreatArgs)
		if err != nil {
			b.Fatal(err)
		}
		castArgs, err = instance.Pin(castArgs)
		if err != nil {
			b.Fatal(err)
		}
	}
	return func(count int) {
		for mobIndex := range count {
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

			var callErr error
			if first {
				_, callErr = instance.Call1(chunk, luascript.CallOptions{}, ctxVal, args)
			} else {
				_, callErr = instance.Call(chunk, luascript.CallOptions{}, ctxVal, args)
			}
			if callErr != nil {
				b.Fatalf("mob %d failed: %v", mobIndex, callErr)
			}
		}
	}
}
