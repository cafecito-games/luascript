package luascript_test

import (
	"testing"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

func FuzzCompileAndEval(f *testing.F) {
	seeds := []string{
		`return 1 + 2`,
		`return [[]]`,
		`return string.format("%")`,
		`return string.match("aaa", "()%1")`,
		`while true do end`,
		`local s = "a"; for i = 1, 30 do s = s .. s end`,
		`return function(ctx, args) return "running" end`,
	}
	for _, seed := range seeds {
		f.Add([]byte(seed))
	}

	instance, err := luascript.NewVM(luascript.VMOptions{
		Limits: luascript.Limits{
			MaxSourceBytes:    4096,
			MaxExecutionUnits: 2_000,
			MaxMemoryBytes:    32 * 1024,
		},
	})
	if err != nil {
		f.Fatal(err)
	}

	f.Fuzz(func(_ *testing.T, source []byte) {
		chunk, compileErr := luascript.Compile("fuzz.lua", source, luascript.CompileOptions{
			MaxSourceBytes: 4096,
		})
		if compileErr != nil {
			return
		}
		_, _ = instance.Eval(chunk, luascript.CallOptions{})
	})
}
