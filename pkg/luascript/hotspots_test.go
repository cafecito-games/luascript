package luascript_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

// Measure one warm, checked call. Validate the workload before starting the timer.
func benchmarkIntCall(b *testing.B, source string, arg luascript.Value, pin bool, want int64) {
	b.Helper()
	chunk, err := luascript.Compile("bench.lua", []byte(source), luascript.CompileOptions{})
	if err != nil {
		b.Fatal(err)
	}
	limits := luascript.DefaultLimits()
	limits.MaxExecutionUnits = 10_000_000
	limits.MaxMemoryBytes = 16 << 20
	vm, err := luascript.NewVM(luascript.VMOptions{Limits: limits})
	if err != nil {
		b.Fatal(err)
	}
	if pin {
		arg, err = vm.Pin(arg)
		if err != nil {
			b.Fatal(err)
		}
	}
	args := []luascript.Value{arg}
	result, err := vm.Call1(chunk, luascript.CallOptions{}, args...)
	if err != nil {
		b.Fatal(err)
	}
	if got, ok := result.AsInt(); !ok || got != want {
		b.Fatalf("got %v, want integer %d", result, want)
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := vm.Call1(chunk, luascript.CallOptions{}, args...); err != nil {
			b.Fatal(err)
		}
	}
}

// Keep the tick's eight keys and the Lua work fixed. The callbacks are
// deliberately never invoked so we can measure the cost of exposing them.
func BenchmarkTickContext(b *testing.B) {
	const source = "return function(ctx) return ctx.self_hp + ctx.distance + ctx.tick end"
	for _, shape := range []string{"Scalars", "Callbacks"} {
		fields := map[string]luascript.Value{
			"self_hp": luascript.Int(20), "distance": luascript.Int(3),
			"has_target": luascript.Bool(true), "tick": luascript.Int(100),
		}
		for _, name := range []string{"attack", "chase", "retreat", "cast"} {
			fields[name] = luascript.Int(1)
			if shape == "Callbacks" {
				fields[name] = luascript.Func(name, func(*luascript.HostCall) ([]luascript.Value, error) {
					return nil, nil
				})
			}
		}
		b.Run(shape+"/Build", func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				luascript.FrozenTable(fields)
			}
		})
		ctx := luascript.FrozenTable(fields)
		b.Run(shape+"/Call", func(b *testing.B) {
			benchmarkIntCall(b, source, ctx, false, 123)
		})
		b.Run(shape+"/PinnedCall", func(b *testing.B) {
			benchmarkIntCall(b, source, ctx, true, 123)
		})
	}
}

// Split benchmarks/scripts.go's string_heavy workload at the library calls.
// Each operation processes the same batch. Build intermediate inputs in Go.
func BenchmarkStringPipeline(b *testing.B) {
	const count = 5000
	parts := make([]string, count)
	values := make([]luascript.Value, count)
	for i := range parts {
		parts[i] = fmt.Sprintf("item_%d=%d", i+1, (i+1)*2)
		values[i] = luascript.String(parts[i])
	}
	joined := strings.Join(parts, ";")
	b.Run("Format", func(b *testing.B) {
		benchmarkIntCall(b, `
			return function(n)
				local size = 0
				for i = 1, n do
					size = size + #string.format("item_%d=%d", i, i * 2)
				end
				return size
			end`, luascript.Int(count), false, int64(len(joined)-count+1))
	})
	b.Run("Concat", func(b *testing.B) {
		benchmarkIntCall(b, `
			return function(parts)
				return #table.concat(parts, ";")
			end`, luascript.FrozenList(values), true, int64(len(joined)))
	})
	b.Run("Gmatch", func(b *testing.B) {
		benchmarkIntCall(b, `
			return function(joined)
				local count = 0
				for _ in string.gmatch(joined, "item_%d+=%d+") do
					count = count + 1
				end
				return count
			end`, luascript.String(joined), false, count)
	})
}

// BenchmarkStringHeavy runs the complete string_heavy pipeline from benchmarks/scripts.go.
func BenchmarkStringHeavy(b *testing.B) {
	benchmarkIntCall(b, `
		return function(n)
			local parts = {}
			for i = 1, n do
				parts[i] = string.format("item_%d=%d", i, i * 2)
			end
			local joined = table.concat(parts, ";")
			local count = 0
			for _ in string.gmatch(joined, "item_%d+=%d+") do
				count = count + 1
			end
			return count
		end`, luascript.Int(5000), false, 5000)
}

// BenchmarkCombatLog normalizes two unit IDs per event and totals the damage.
func BenchmarkCombatLog(b *testing.B) {
	var log strings.Builder
	var total int64
	for i := range 1000 {
		damage := i%50 + 1
		fmt.Fprintf(&log, "unit_%d hits unit_%d for %d\n", i%100, (i+1)%100, damage)
		total += int64(damage)
	}
	// Both substitutions shorten the line by one byte each.
	want := int64(log.Len()-2000)*1_000_000 + total
	benchmarkIntCall(b, `
		return function(log)
			local normalized, n = string.gsub(log, "unit_(%d+)", "mob:%1")
			assert(n == 2000)
			local total = 0
			for damage in string.gmatch(normalized, "for (%d+)") do
				total = total + tonumber(damage)
			end
			return #normalized * 1000000 + total
		end`, luascript.String(log.String()), false, want)
}
