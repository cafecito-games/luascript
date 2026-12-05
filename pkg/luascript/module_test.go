package luascript_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

func compileTestModule(t *testing.T, name, source string) *luascript.Chunk {
	t.Helper()
	chunk, err := luascript.Compile(name, []byte(source), luascript.CompileOptions{})
	require.NoError(t, err)
	return chunk
}

func mapModuleLoader(modules map[string]*luascript.Chunk) luascript.ModuleLoader {
	return func(name string) (*luascript.Chunk, error) {
		chunk, ok := modules[name]
		if !ok {
			return nil, fmt.Errorf("unknown module %q", name)
		}
		return chunk, nil
	}
}

func TestRequireAbsentWithoutModuleLoader(t *testing.T) {
	instance, err := luascript.NewVM(luascript.VMOptions{})
	require.NoError(t, err)

	chunk := compileTestModule(t, "no_require.lua", `return type(require)`)
	result, err := instance.Eval(chunk, luascript.CallOptions{})
	require.NoError(t, err)
	text, ok := result.First().AsString()
	require.True(t, ok)
	require.Equal(t, "nil", text)
}

func TestVMOptionsModuleLimitsValidation(t *testing.T) {
	_, err := luascript.NewVM(luascript.VMOptions{MaxModules: -1})
	require.ErrorIs(t, err, luascript.ErrInvalidLimits)

	_, err = luascript.NewVM(luascript.VMOptions{MaxRequireDepth: -1})
	require.ErrorIs(t, err, luascript.ErrInvalidLimits)
}

func TestRequireBasicReturnKindsAndModnameArg(t *testing.T) {
	modules := map[string]*luascript.Chunk{
		"math_helpers": compileTestModule(t, "math_helpers.lua", `
			local modname = ...
			return {
				name = modname,
				double = function(x) return x * 2 end,
			}
		`),
		"fn_mod": compileTestModule(t, "fn_mod.lua", `
			return function(x) return x + 10 end
		`),
		"nil_mod": compileTestModule(t, "nil_mod.lua", `
			local x = 1 + 1
		`),
	}

	instance, err := luascript.NewStrictVM(luascript.VMOptions{
		ModuleLoader: mapModuleLoader(modules),
	})
	require.NoError(t, err)

	chunk := compileTestModule(t, "main.lua", `
		local mh = require("math_helpers")
		local fn = require("fn_mod")
		local empty = require("nil_mod")
		return mh.name, mh.double(21), fn(5), empty
	`)

	result, err := instance.Eval(chunk, luascript.CallOptions{})
	require.NoError(t, err)
	require.Len(t, result.Values, 4)

	name, ok := result.Values[0].AsString()
	require.True(t, ok)
	require.Equal(t, "math_helpers", name)

	doubled, ok := result.Values[1].AsInt()
	require.True(t, ok)
	require.Equal(t, int64(42), doubled)

	added, ok := result.Values[2].AsInt()
	require.True(t, ok)
	require.Equal(t, int64(15), added)

	emptyVal, ok := result.Values[3].AsBool()
	require.True(t, ok)
	require.True(t, emptyVal)
}

func TestRequirePerCallCacheAndCrossCallIsolation(t *testing.T) {
	loaderCalls := 0
	counterMod := compileTestModule(t, "counter.lua", `
		load_count = (load_count or 0) + 1
		return { count = 0 }
	`)

	instance, err := luascript.NewVM(luascript.VMOptions{
		ModuleLoader: func(name string) (*luascript.Chunk, error) {
			if name == "counter" {
				loaderCalls++
				return counterMod, nil
			}
			return nil, fmt.Errorf("missing %s", name)
		},
	})
	require.NoError(t, err)

	script := compileTestModule(t, "use_counter.lua", `
		local a = require("counter")
		a.count = a.count + 1
		local b = require("counter")
		b.count = b.count + 1
		local c = require("counter")
		return a == b, b == c, c.count, load_count
	`)

	// First call: module body executes once, all three requires share one table.
	first, err := instance.Eval(script, luascript.CallOptions{})
	require.NoError(t, err)
	require.Equal(t, 1, loaderCalls)
	require.Len(t, first.Values, 4)

	eqAB, _ := first.Values[0].AsBool()
	eqBC, _ := first.Values[1].AsBool()
	count1, _ := first.Values[2].AsInt()
	loads1, _ := first.Values[3].AsInt()
	require.True(t, eqAB)
	require.True(t, eqBC)
	require.Equal(t, int64(2), count1)
	require.Equal(t, int64(1), loads1)

	// Second call on the same pooled VM: module state must NOT leak from first call.
	second, err := instance.Eval(script, luascript.CallOptions{})
	require.NoError(t, err)
	require.Equal(t, 2, loaderCalls)

	count2, _ := second.Values[2].AsInt()
	loads2, _ := second.Values[3].AsInt()
	require.Equal(t, int64(2), count2)
	require.Equal(t, int64(1), loads2)

	// Determinism: usage must be identical between first and second call on pooled VM.
	require.Equal(t, first.Usage, second.Usage)

	// Reset also preserves isolation and determinism.
	require.NoError(t, instance.Reset(luascript.Limits{}))
	third, err := instance.Eval(script, luascript.CallOptions{})
	require.NoError(t, err)
	require.Equal(t, first.Usage, third.Usage)
	count3, _ := third.Values[2].AsInt()
	require.Equal(t, int64(2), count3)
}

func TestRequireCycleDetection(t *testing.T) {
	modules := map[string]*luascript.Chunk{
		"self": compileTestModule(t, "self.lua", `return require("self")`),
		"a":    compileTestModule(t, "a.lua", `return require("b")`),
		"b":    compileTestModule(t, "b.lua", `return require("c")`),
		"c":    compileTestModule(t, "c.lua", `return require("a")`),
	}

	instance, err := luascript.NewVM(luascript.VMOptions{
		ModuleLoader: mapModuleLoader(modules),
	})
	require.NoError(t, err)

	direct := compileTestModule(t, "direct.lua", `
		local ok, err = pcall(require, "self")
		return ok, err
	`)
	result, err := instance.Eval(direct, luascript.CallOptions{})
	require.NoError(t, err)
	okVal, _ := result.Values[0].AsBool()
	errText, _ := result.Values[1].AsString()
	require.False(t, okVal)
	require.Contains(t, errText, "circular require detected: self -> self")

	indirect := compileTestModule(t, "indirect.lua", `
		local ok, err = pcall(require, "a")
		return ok, err
	`)
	result, err = instance.Eval(indirect, luascript.CallOptions{})
	require.NoError(t, err)
	okVal, _ = result.Values[0].AsBool()
	errText, _ = result.Values[1].AsString()
	require.False(t, okVal)
	require.Contains(t, errText, "circular require detected: a -> b -> c -> a")
}

func TestRequireCapsMaxModulesAndDepth(t *testing.T) {
	modules := map[string]*luascript.Chunk{
		"m1": compileTestModule(t, "m1.lua", `return 1`),
		"m2": compileTestModule(t, "m2.lua", `return 2`),
		"m3": compileTestModule(t, "m3.lua", `return 3`),
		"d1": compileTestModule(t, "d1.lua", `return require("d2")`),
		"d2": compileTestModule(t, "d2.lua", `return require("d3")`),
		"d3": compileTestModule(t, "d3.lua", `return 42`),
	}

	countVM, err := luascript.NewVM(luascript.VMOptions{
		ModuleLoader: mapModuleLoader(modules),
		MaxModules:   2,
	})
	require.NoError(t, err)

	overCount := compileTestModule(t, "over_count.lua", `
		require("m1")
		require("m2")
		local ok, err = pcall(require, "m3")
		return ok, err
	`)
	res, err := countVM.Eval(overCount, luascript.CallOptions{})
	require.NoError(t, err)
	okVal, _ := res.Values[0].AsBool()
	errText, _ := res.Values[1].AsString()
	require.False(t, okVal)
	require.Contains(t, errText, "module limit exceeded (max 2)")

	depthVM, err := luascript.NewVM(luascript.VMOptions{
		ModuleLoader:    mapModuleLoader(modules),
		MaxRequireDepth: 2,
	})
	require.NoError(t, err)

	overDepth := compileTestModule(t, "over_depth.lua", `
		local ok, err = pcall(require, "d1")
		return ok, err
	`)
	res, err = depthVM.Eval(overDepth, luascript.CallOptions{})
	require.NoError(t, err)
	okVal, _ = res.Values[0].AsBool()
	errText, _ = res.Values[1].AsString()
	require.False(t, okVal)
	require.Contains(t, errText, "require depth limit exceeded (max 2)")
}

func TestRequireQuotaEnforcementAndCharging(t *testing.T) {
	modules := map[string]*luascript.Chunk{
		"cpu_bomb": compileTestModule(t, "cpu_bomb.lua", `
			local s = 0
			for i = 1, 100000 do
				s = s + i
			end
			return s
		`),
		"mem_bomb": compileTestModule(t, "mem_bomb.lua", `
			local t = {}
			local s = string.rep("a", 1024)
			for i = 1, 1000 do
				t[i] = s .. tostring(i)
			end
			return t
		`),
		"small": compileTestModule(t, "small.lua", `
			return { a = 1, b = 2, c = 3 }
		`),
	}

	limits := luascript.Limits{
		MaxSourceBytes:    luascript.DefaultMaxSourceBytes,
		MaxExecutionUnits: 5_000,
		MaxMemoryBytes:    64 * 1024,
	}
	instance, err := luascript.NewVM(luascript.VMOptions{
		Limits:       limits,
		ModuleLoader: mapModuleLoader(modules),
	})
	require.NoError(t, err)

	// Runaway loop inside required module cannot be caught by pcall.
	cpuScript := compileTestModule(t, "cpu.lua", `
		local ok, err = pcall(require, "cpu_bomb")
		return ok, err
	`)
	_, err = instance.Eval(cpuScript, luascript.CallOptions{})
	require.ErrorIs(t, err, luascript.ErrExecutionLimitExceeded)

	// Memory bomb inside required module cannot be caught by pcall.
	memScript := compileTestModule(t, "mem.lua", `
		local ok, err = pcall(require, "mem_bomb")
		return ok, err
	`)
	_, err = instance.Eval(memScript, luascript.CallOptions{})
	require.ErrorIs(t, err, luascript.ErrMemoryLimitExceeded)

	// Requiring a module charges both CPU and memory to the calling script's usage.
	baseline := compileTestModule(t, "baseline.lua", `return 1`)
	withReq := compileTestModule(t, "with_req.lua", `
		local m = require("small")
		return m.a
	`)
	baseRes, err := instance.Eval(baseline, luascript.CallOptions{})
	require.NoError(t, err)
	reqRes, err := instance.Eval(withReq, luascript.CallOptions{})
	require.NoError(t, err)
	require.Greater(t, reqRes.Usage.ExecutionUnits, baseRes.Usage.ExecutionUnits)
	require.Greater(t, reqRes.Usage.MemoryBytes, baseRes.Usage.MemoryBytes)
}

func TestRequireLoaderErrorsAndPanics(t *testing.T) {
	failOnce := true
	flakyChunk := compileTestModule(t, "flaky.lua", `error("boom inside module")`)

	instance, err := luascript.NewVM(luascript.VMOptions{
		ModuleLoader: func(name string) (*luascript.Chunk, error) {
			switch name {
			case "err":
				return nil, errors.New("not in manifest")
			case "nilchunk":
				return nil, nil
			case "panic":
				panic("loader exploded")
			case "flaky":
				if failOnce {
					failOnce = false
					return flakyChunk, nil
				}
				return compileTestModule(t, "flaky_ok.lua", `return "recovered"`), nil
			default:
				return nil, fmt.Errorf("missing %s", name)
			}
		},
	})
	require.NoError(t, err)

	// Loader returning error is catchable via pcall.
	errScript := compileTestModule(t, "err_script.lua", `
		local ok1, e1 = pcall(require, "err")
		local ok2, e2 = pcall(require, "nilchunk")
		local ok3, e3 = pcall(require)
		local ok4, e4 = pcall(require, {})
		return ok1, e1, ok2, e2, ok3, e3, ok4, e4
	`)
	res, err := instance.Eval(errScript, luascript.CallOptions{})
	require.NoError(t, err)
	ok1, _ := res.Values[0].AsBool()
	e1, _ := res.Values[1].AsString()
	ok2, _ := res.Values[2].AsBool()
	e2, _ := res.Values[3].AsString()
	ok3, _ := res.Values[4].AsBool()
	ok4, _ := res.Values[6].AsBool()
	require.False(t, ok1)
	require.Contains(t, e1, "module 'err' not found: not in manifest")
	require.False(t, ok2)
	require.Contains(t, e2, "module 'nilchunk' not found")
	require.False(t, ok3)
	require.False(t, ok4)

	// Failed module is removed from loading state so a later require in the same call works.
	retryScript := compileTestModule(t, "retry.lua", `
		local ok1, e1 = pcall(require, "flaky")
		local val = require("flaky")
		return ok1, e1, val
	`)
	res, err = instance.Eval(retryScript, luascript.CallOptions{})
	require.NoError(t, err)
	retryOK, _ := res.Values[0].AsBool()
	retryVal, _ := res.Values[2].AsString()
	require.False(t, retryOK)
	require.Equal(t, "recovered", retryVal)

	// Loader panic surfaces as *luascript.PanicError even inside pcall.
	panicScript := compileTestModule(t, "panic_script.lua", `
		local ok, err = pcall(require, "panic")
		return ok, err
	`)
	_, err = instance.Eval(panicScript, luascript.CallOptions{})
	var panicErr *luascript.PanicError
	require.ErrorAs(t, err, &panicErr)
	require.Equal(t, "loader exploded", panicErr.Value)
}

func TestRequireWorksWithCallAndGlobalOverride(t *testing.T) {
	modules := map[string]*luascript.Chunk{
		"greeter": compileTestModule(t, "greeter.lua", `
			return function(who) return "hello " .. who end
		`),
	}
	instance, err := luascript.NewVM(luascript.VMOptions{
		ModuleLoader: mapModuleLoader(modules),
	})
	require.NoError(t, err)

	chunk := compileTestModule(t, "call_entry.lua", `
		local greet = require("greeter")
		return function(name)
			return greet(name)
		end
	`)
	res, err := instance.Call(chunk, luascript.CallOptions{}, luascript.String("world"))
	require.NoError(t, err)
	greeting, ok := res.First().AsString()
	require.True(t, ok)
	require.Equal(t, "hello world", greeting)

	// Overriding require with Nil() removes it from _ENV for that call.
	checkNil := compileTestModule(t, "hide_require.lua", `return type(require)`)
	res, err = instance.Eval(checkNil, luascript.CallOptions{
		Globals: map[string]luascript.Value{"require": luascript.Nil()},
	})
	require.NoError(t, err)
	kind, _ := res.First().AsString()
	require.Equal(t, "nil", kind)
}
