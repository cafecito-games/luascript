package runtime_test

import (
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/internal/compiler"
	rt "github.com/cafecito-games/luascript/internal/runtime"
)

func compileAndLoadCode(t *testing.T, name, source string) *rt.Code {
	t.Helper()
	unit, err := compiler.Compile(name, []byte(source), compiler.Options{})
	require.NoError(t, err)
	loader := rt.New(io.Discard)
	closure := loader.LoadLuaUnitWithOrigin(unit.Code, rt.NilValue, unit.FromBinary)
	return closure.Code
}

func TestDetectStatelessCallTargetPositiveAndParity(t *testing.T) {
	cases := []struct {
		name            string
		source          string
		needsEnvUpvalue bool
	}{
		{
			name:            "ZeroGlobalArgs",
			source:          `return function(a, b) return a + b end`,
			needsEnvUpvalue: false,
		},
		{
			name:            "ZeroGlobalZeroArgs",
			source:          `return function() return 42 end`,
			needsEnvUpvalue: false,
		},
		{
			name:            "ZeroGlobalVarargs",
			source:          `return function(...) return ... end`,
			needsEnvUpvalue: false,
		},
		{
			name:            "ZeroGlobalInnerLocals",
			source:          `return function(x) local y = x * 2 return y + 1 end`,
			needsEnvUpvalue: false,
		},
		{
			name:            "ZeroGlobalNestedClosure",
			source:          `return function(x) return function(y) return x + y end end`,
			needsEnvUpvalue: false,
		},
		{
			name:            "GlobalMathAbs",
			source:          `return function(ctx, args) return math.abs(ctx.hp - args.threshold) end`,
			needsEnvUpvalue: true,
		},
		{
			name:            "DirectEnvAccess",
			source:          `return function() return _ENV end`,
			needsEnvUpvalue: true,
		},
		{
			name:            "GlobalPairsLoop",
			source:          `return function(tbl) local s = 0 for _, v in pairs(tbl) do s = s + v end return s end`,
			needsEnvUpvalue: true,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			codeBlock := compileAndLoadCode(t, testCase.name+".lua", testCase.source)
			target := codeBlock.StatelessCallTarget()
			require.NotNil(t, target, "expected chunk to be recognized as stateless")
			assert.NotNil(t, target.Inner)
			assert.Equal(t, testCase.needsEnvUpvalue, target.NeedsEnvUpvalue)
			assert.Positive(t, target.OuterCPU)
			assert.Positive(t, target.OuterClosureMem)
			assert.Positive(t, target.OuterFrameMem)
			assert.Greater(t, target.OuterPeakMem, target.OuterClosureMem+target.OuterFrameMem)

			// Compare against actually running the outer chunk on a fresh runtime.
			runtimeInstance := rt.New(io.Discard, rt.WithClosurePool())
			runtimeInstance.ResetObjectIDs(1000)
			env := runtimeInstance.NewTable()
			envCell := rt.NewCell(rt.TableValue(env))
			idBefore := runtimeInstance.ObjectIDCounter()

			var resultBuf [1]rt.Value
			term := rt.NewTermination(nil, resultBuf[:], nil)
			def := rt.RuntimeContextDef{
				HardLimits: rt.RuntimeResources{
					Cpu:    10000,
					Memory: 1 << 20,
				},
			}
			usedNormal, err := runtimeInstance.MainThread().CallContextUsage(def, func() error {
				outerClosure := rt.NewClosure(runtimeInstance, codeBlock)
				if codeBlock.UpvalueCount > 0 {
					outerClosure.AddUpvalue(envCell)
				}
				return rt.Call(runtimeInstance.MainThread(), rt.FunctionValue(outerClosure), nil, term)
			})
			require.NoError(t, err)
			idAfterNormal := runtimeInstance.ObjectIDCounter()

			// Now simulate the fast path on a fresh runtime and verify exact parity.
			fastRuntime := rt.New(io.Discard, rt.WithClosurePool())
			fastRuntime.ResetObjectIDs(1000)
			fastEnv := fastRuntime.NewTable()
			fastEnvCell := rt.NewCell(rt.TableValue(fastEnv))
			require.Equal(t, idBefore, fastRuntime.ObjectIDCounter())

			usedFast, err := fastRuntime.MainThread().CallContextUsage(def, func() error {
				require.True(t, fastRuntime.HasHeadroom(target.OuterCPU, target.OuterPeakMem))
				fastRuntime.RequireMem(target.OuterClosureMem + target.OuterFrameMem)
				fastRuntime.AdvanceObjectID()
				fastRuntime.RequireCPU(target.OuterCPU)
				innerClosure := rt.NewClosure(fastRuntime, target.Inner)
				if target.NeedsEnvUpvalue {
					innerClosure.AddUpvalue(fastEnvCell)
				}
				fastRuntime.ReleaseMem(target.OuterFrameMem)
				return nil
			})
			require.NoError(t, err)
			idAfterFast := fastRuntime.ObjectIDCounter()

			assert.Equal(t, usedNormal.Cpu, usedFast.Cpu, "CPU usage mismatch")
			assert.Equal(t, usedNormal.Memory, usedFast.Memory, "memory usage mismatch")
			assert.Equal(t, idAfterNormal, idAfterFast, "object ID counter mismatch")
		})
	}
}

func TestDetectStatelessCallTargetNegative(t *testing.T) {
	cases := []struct {
		name   string
		source string
	}{
		{
			name:   "CapturedLocal",
			source: `local x = 1; return function() return x end`,
		},
		{
			name:   "MutableUpvalue",
			source: `local count = 0; return function() count = count + 1; return count end`,
		},
		{
			name:   "SideEffectBeforeReturn",
			source: `print("init"); return function() return 1 end`,
		},
		{
			name:   "GlobalAssignmentBeforeReturn",
			source: `foo = 1; return function() return foo end`,
		},
		{
			name:   "GlobalDeclarationBeforeReturn",
			source: `global foo = 1; return function() return foo end`,
		},
		{
			name:   "MultipleReturnWithSideEffect",
			source: `return function() return 1 end, side_effect()`,
		},
		{
			name:   "MultipleReturnValues",
			source: `return function() return 1 end, 2`,
		},
		{
			name:   "NonFunctionReturn",
			source: `return 42`,
		},
		{
			name:   "EmptyReturn",
			source: `return`,
		},
		{
			name:   "RecursiveLocalFunction",
			source: `local function fact(n) if n <= 1 then return 1 end return n * fact(n - 1) end; return fact`,
		},
		{
			name:   "ImmediateFactoryCall",
			source: `return (function() return function() return 1 end end)()`,
		},
		{
			name:   "ConditionalReturn",
			source: `if flag then return function() return 1 end end; return function() return 2 end`,
		},
		{
			name:   "OuterVarargsUsed",
			source: `local first = ...; return function() return first end`,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			codeBlock := compileAndLoadCode(t, testCase.name+".lua", testCase.source)
			assert.Nil(t, codeBlock.StatelessCallTarget(), "chunk must not be treated as stateless")
		})
	}
}
