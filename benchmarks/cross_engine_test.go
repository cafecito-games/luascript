package benchmarks

import (
	"context"
	"fmt"
	"math"
	"testing"

	shopifylua "github.com/Shopify/go-lua"
	"github.com/folbricht/glua"
	lunar "github.com/mmcdole/lunar"
	gopherlua "github.com/yuin/gopher-lua"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

type preparedEngine struct {
	run   func() (int64, error)
	close func()
}

type engineSpec struct {
	name    string
	skip    func(script benchmarkScript) bool
	prepare func(script benchmarkScript) (*preparedEngine, error)
}

var benchmarkLimits = luascript.Limits{
	MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
	MaxExecutionUnits: 1 << 40,
	MaxMemoryBytes:    1 << 30,
}

var benchmarkEngines = []engineSpec{
	{
		name:    "luascript",
		prepare: prepareLuascriptWithReset,
	},
	{
		name:    "luascript_no_reset",
		prepare: prepareLuascriptWithoutReset,
	},
	{
		name:    "luascript_unchecked",
		prepare: prepareLuascriptUnchecked,
	},
	{
		name:    "gopher_lua",
		prepare: prepareGopherLua,
	},
	{
		name:    "lunar",
		prepare: prepareLunar,
	},
	{
		name:    "glua",
		prepare: prepareGLua,
	},
	{
		name: "shopify_go_lua",
		skip: func(script benchmarkScript) bool {
			return script.skipShopifyGoLua
		},
		prepare: prepareShopifyGoLua,
	},
}

func prepareLuascriptWithReset(script benchmarkScript) (*preparedEngine, error) {
	chunk, err := luascript.Compile(script.name, []byte(script.source), luascript.CompileOptions{})
	if err != nil {
		return nil, err
	}
	instance, err := luascript.NewVM(luascript.VMOptions{Limits: benchmarkLimits})
	if err != nil {
		return nil, err
	}
	return &preparedEngine{
		run: func() (int64, error) {
			if resetErr := instance.Reset(benchmarkLimits); resetErr != nil {
				return 0, resetErr
			}
			result, evalErr := instance.Eval(chunk, luascript.CallOptions{})
			if evalErr != nil {
				return 0, evalErr
			}
			return extractLuascriptInt64(result.First())
		},
		close: func() {},
	}, nil
}

// prepareLuascriptUnchecked measures VMOptions.UncheckedBytecode, which runs
// compiler-produced, verified bytecode without re-checking register, opcode,
// and constant indexes. It is off by default; this row is what the option buys.
// Chunks loaded from binary always run bounds-checked regardless.
func prepareLuascriptUnchecked(script benchmarkScript) (*preparedEngine, error) {
	chunk, err := luascript.Compile(script.name, []byte(script.source), luascript.CompileOptions{})
	if err != nil {
		return nil, err
	}
	instance, err := luascript.NewVM(luascript.VMOptions{
		Limits:            benchmarkLimits,
		UncheckedBytecode: true,
	})
	if err != nil {
		return nil, err
	}
	return &preparedEngine{
		run: func() (int64, error) {
			if resetErr := instance.Reset(benchmarkLimits); resetErr != nil {
				return 0, resetErr
			}
			result, evalErr := instance.Eval(chunk, luascript.CallOptions{})
			if evalErr != nil {
				return 0, evalErr
			}
			return extractLuascriptInt64(result.First())
		},
		close: func() {},
	}, nil
}

func prepareLuascriptWithoutReset(script benchmarkScript) (*preparedEngine, error) {
	chunk, err := luascript.Compile(script.name, []byte(script.source), luascript.CompileOptions{})
	if err != nil {
		return nil, err
	}
	instance, err := luascript.NewVM(luascript.VMOptions{Limits: benchmarkLimits})
	if err != nil {
		return nil, err
	}
	return &preparedEngine{
		run: func() (int64, error) {
			result, evalErr := instance.Eval(chunk, luascript.CallOptions{})
			if evalErr != nil {
				return 0, evalErr
			}
			return extractLuascriptInt64(result.First())
		},
		close: func() {},
	}, nil
}

func extractLuascriptInt64(value luascript.Value) (int64, error) {
	if intValue, ok := value.AsInt(); ok {
		return intValue, nil
	}
	if floatValue, ok := value.AsFloat(); ok {
		return exactFloatToInt64(floatValue)
	}
	return 0, fmt.Errorf("unexpected luascript return kind: %v", value.Kind())
}

func prepareGopherLua(script benchmarkScript) (*preparedEngine, error) {
	state := gopherlua.NewState(gopherlua.Options{
		RegistrySize:     1024,
		RegistryMaxSize:  1 << 20,
		RegistryGrowStep: 4096,
	})
	compiled, err := state.LoadString(script.source)
	if err != nil {
		state.Close()
		return nil, err
	}
	callParams := gopherlua.P{
		Fn:      compiled,
		NRet:    1,
		Protect: true,
	}
	return &preparedEngine{
		run: func() (int64, error) {
			if callErr := state.CallByParam(callParams); callErr != nil {
				return 0, callErr
			}
			returned := state.Get(-1)
			state.Pop(1)
			numberValue, ok := returned.(gopherlua.LNumber)
			if !ok {
				return 0, fmt.Errorf("unexpected gopher-lua return type: %T", returned)
			}
			return exactFloatToInt64(float64(numberValue))
		},
		close: state.Close,
	}, nil
}

func prepareLunar(script benchmarkScript) (*preparedEngine, error) {
	state, err := lunar.New(lunar.Options{
		Libraries: lunar.CoreLibraries(),
	})
	if err != nil {
		return nil, err
	}
	compiled, err := state.LoadString(script.name, script.source)
	if err != nil {
		_ = state.Close()
		return nil, err
	}
	callable := compiled.Value()
	return &preparedEngine{
		run: func() (int64, error) {
			returned, callErr := state.CallOne(callable)
			if callErr != nil {
				return 0, callErr
			}
			numberValue, ok := returned.AsNumber()
			if !ok {
				return 0, fmt.Errorf("unexpected lunar return kind: %v", returned.Kind())
			}
			return exactFloatToInt64(numberValue)
		},
		close: func() {
			_ = state.Close()
		},
	}, nil
}

func prepareGLua(script benchmarkScript) (*preparedEngine, error) {
	ctx := context.Background()
	runtime, err := glua.New(glua.Limits{
		Steps:      1 << 40,
		AllocBytes: 1 << 30,
	})
	if err != nil {
		return nil, err
	}
	wrapped := "function run()\n" + script.source + "\nend\n"
	loaded, err := runtime.Load(ctx, script.name, wrapped)
	if err != nil {
		return nil, err
	}
	runFunc, err := loaded.Func0[int64]("run")
	if err != nil {
		return nil, err
	}
	return &preparedEngine{
		run: func() (int64, error) {
			return runFunc(ctx)
		},
		close: func() {},
	}, nil
}

func prepareShopifyGoLua(script benchmarkScript) (*preparedEngine, error) {
	state := shopifylua.NewState()
	shopifylua.OpenLibraries(state)
	if err := shopifylua.LoadBuffer(state, script.source, script.name, "t"); err != nil {
		return nil, err
	}
	return &preparedEngine{
		run: func() (int64, error) {
			state.PushValue(1)
			if err := state.ProtectedCall(0, 1, 0); err != nil {
				return 0, err
			}
			numberValue, ok := state.ToNumber(-1)
			state.Pop(1)
			if !ok {
				return 0, fmt.Errorf("unexpected go-lua return value")
			}
			return exactFloatToInt64(numberValue)
		},
		close: func() {},
	}, nil
}

func exactFloatToInt64(value float64) (int64, error) {
	if math.Trunc(value) != value {
		return 0, fmt.Errorf("expected integral number, got %v", value)
	}
	return int64(value), nil
}

func TestCrossEngineCorrectness(t *testing.T) {
	for _, script := range benchmarkScripts {
		t.Run(script.name, func(t *testing.T) {
			for _, engine := range benchmarkEngines {
				if engine.skip != nil && engine.skip(script) {
					continue
				}
				t.Run(engine.name, func(t *testing.T) {
					prepared, err := engine.prepare(script)
					if err != nil {
						t.Fatalf("prepare %s/%s: %v", engine.name, script.name, err)
					}
					defer prepared.close()

					for iteration := range 2 {
						got, runErr := prepared.run()
						if runErr != nil {
							t.Fatalf("run %s/%s (iteration %d): %v", engine.name, script.name, iteration+1, runErr)
						}
						if got != script.expectedResult {
							t.Fatalf("%s/%s (iteration %d): got %d, want %d", engine.name, script.name, iteration+1, got, script.expectedResult)
						}
					}
				})
			}
		})
	}
}

func BenchmarkCrossEngine(b *testing.B) {
	for _, script := range benchmarkScripts {
		b.Run(script.name, func(b *testing.B) {
			for _, engine := range benchmarkEngines {
				if engine.skip != nil && engine.skip(script) {
					continue
				}
				b.Run(engine.name, func(b *testing.B) {
					prepared, err := engine.prepare(script)
					if err != nil {
						b.Fatalf("prepare %s/%s: %v", engine.name, script.name, err)
					}
					defer prepared.close()

					var sink int64
					b.ReportAllocs()
					b.ResetTimer()
					for range b.N {
						got, runErr := prepared.run()
						if runErr != nil {
							b.Fatalf("run %s/%s: %v", engine.name, script.name, runErr)
						}
						sink = got
					}
					b.StopTimer()
					if sink != script.expectedResult {
						b.Fatalf("%s/%s: got %d, want %d", engine.name, script.name, sink, script.expectedResult)
					}
				})
			}
		})
	}
}
