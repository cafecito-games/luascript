package luascript_test

import (
	"testing"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

func FuzzLoadChunk(f *testing.F) {
	seeds := []string{
		`return 1 + 2`,
		`local s = 0; for i = 1, 10 do s = s + i end; return s`,
		`local function f(x) return x * 2 end; return f(21)`,
	}
	for _, src := range seeds {
		chunk, err := luascript.Compile("seed.lua", []byte(src), luascript.CompileOptions{})
		if err != nil {
			f.Fatalf("compile seed: %v", err)
		}
		raw, err := chunk.MarshalBinary()
		if err != nil {
			f.Fatalf("marshal seed: %v", err)
		}
		f.Add(raw)
	}
	f.Add([]byte("\x1bLSC\x00\x01\x00\x01\x00\x00\x00\x00\x00\x00\x00\x00"))
	f.Add([]byte("not a chunk"))

	limits := luascript.Limits{
		MaxSourceBytes:    16 * 1024,
		MaxExecutionUnits: 2000,
		MaxMemoryBytes:    32 * 1024,
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		chunk, err := luascript.LoadChunkWithOptions(data, luascript.LoadChunkOptions{
			MaxChunkBytes:  64 * 1024,
			MaxOpcodes:     4096,
			MaxConstants:   512,
			MaxStringBytes: 32 * 1024,
		})
		if err != nil {
			return
		}

		for _, unchecked := range []bool{false, true} {
			vmInstance, err := luascript.NewVM(luascript.VMOptions{
				Limits:            limits,
				UncheckedBytecode: unchecked,
			})
			if err != nil {
				t.Fatalf("NewVM failed: %v", err)
			}
			_, _ = vmInstance.Eval(chunk, luascript.CallOptions{})
		}
	})
}
