package astcomp_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/internal/astcomp"
	"github.com/cafecito-games/luascript/internal/parsing"
	"github.com/cafecito-games/luascript/internal/scanner"
)

func compileSource(src string) error {
	s := scanner.New("test.lua", []byte(src))
	chunk, err := parsing.ParseChunk(s)
	if err != nil {
		return err
	}
	_, _, err = astcomp.CompileLuaChunk("test.lua", chunk)
	return err
}

func TestLabelContinuePatternAndShadowing(t *testing.T) {
	validCases := []struct {
		name string
		src  string
	}{
		{
			name: "idiomatic continue inside loop with outer continue after loop",
			src: `
local items = {1, 2, 3}
for i = 1, #items do
  if items[i] == 2 then goto continue end
  items[i] = items[i] * 2
  ::continue::
end
::continue::
`,
		},
		{
			name: "inner label before outer label of same name",
			src:  "do ::a:: end\n::a::\n",
		},
		{
			name: "two sibling loops reusing continue label",
			src:  "for i=1,2 do ::c:: end\nfor i=1,2 do ::c:: end\n",
		},
		{
			name: "inner goto and label before outer label",
			src:  "do goto a ::a:: end\n::a::\n",
		},
	}
	for _, tc := range validCases {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, compileSource(tc.src))
		})
	}

	invalidCases := []struct {
		name string
		src  string
	}{
		{
			name: "outer label before inner label of same name",
			src:  "::a::\ndo ::a:: end\n",
		},
		{
			name: "duplicate label in same block",
			src:  "::a::\n::a::\n",
		},
		{
			name: "duplicate label separated by local",
			src:  "::a::\nlocal x = 1\n::a::\n",
		},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			err := compileSource(tc.src)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "already defined")
		})
	}
}

func TestGotoIntoLocalScopeDiagnostic(t *testing.T) {
	err := compileSource("do goto l local x = 1 ::l:: return x end")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "<goto l> at line 1 jumps into the scope of 'x'")

	err = compileSource("do\n  if true then goto l end\n  local x = 1\n  local y = 2\n  ::l::\n  return y\nend")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "<goto l> at line 2 jumps into the scope of 'x'")

	err = compileSource("do goto l local function f() end ::l:: return f end")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "<goto l> at line 1 jumps into the scope of 'f'")

	// Label at end of block with no statements or return after it is allowed.
	require.NoError(t, compileSource("do goto l local x = 1 ::l:: end"))
}

func TestBreakOutsideLoopDiagnostic(t *testing.T) {
	cases := []string{
		"break",
		"do break end",
		"if x then break end",
	}
	for _, src := range cases {
		t.Run(src, func(t *testing.T) {
			err := compileSource(src)
			require.Error(t, err)
			var compErr astcomp.Error
			require.ErrorAs(t, err, &compErr)
			assert.Equal(t, "break outside loop", compErr.Message)
			assert.NotContains(t, err.Error(), "<break>")
		})
	}
}

func TestMultipleCloseVariablesInLocalListRejected(t *testing.T) {
	invalidCases := []struct {
		name string
		src  string
	}{
		{
			name: "per-name close attributes",
			src:  "local a <close>, b <close> = nil, nil",
		},
		{
			name: "prefix close attribute with multiple names",
			src:  "local <close> a, b = nil, nil",
		},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			err := compileSource(tc.src)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "multiple to-be-closed variables in local list")
		})
	}

	validCases := []string{
		"local a <close> = nil",
		"local <close> a = nil",
		"local a <close> = nil\nlocal b <close> = nil",
		"local a <close>, b <const> = nil, 1",
	}
	for _, src := range validCases {
		require.NoError(t, compileSource(src), src)
	}
}

func TestCompileLongFlatChains(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "2000-term addition chain",
			src:  "local x = " + strings.Repeat("1+", 2000) + "1",
		},
		{
			name: "2000-link field chain",
			src:  "local a = {}\nlocal x = " + strings.Repeat("a.", 2000) + "a",
		},
		{
			name: "2000 chained calls",
			src:  "local function f() return f end\nf" + strings.Repeat("()", 2000),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, compileSource(tc.src))
		})
	}
}

func generateManyLocalsSource(n int) []byte {
	var b strings.Builder
	b.Grow(n * 16)
	for i := range n {
		fmt.Fprintf(&b, "local a%d = %d\n", i, i)
	}
	return []byte(b.String())
}

func BenchmarkCompileManyLocals(b *testing.B) {
	for _, count := range []int{200, 400, 800, 1600} {
		src := generateManyLocalsSource(count)
		b.Run(fmt.Sprintf("locals_%d", count), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				s := scanner.New("bench.lua", src)
				chunk, err := parsing.ParseChunk(s)
				if err != nil {
					b.Fatal(err)
				}
				if _, _, err := astcomp.CompileLuaChunk("bench.lua", chunk); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestCompileManyLocalsNearLinear(t *testing.T) {
	measure := func(count int) time.Duration {
		src := generateManyLocalsSource(count)
		const runs = 5
		var best time.Duration
		for r := range runs {
			start := time.Now()
			s := scanner.New("linear.lua", src)
			chunk, err := parsing.ParseChunk(s)
			require.NoError(t, err)
			_, _, err = astcomp.CompileLuaChunk("linear.lua", chunk)
			require.NoError(t, err)
			elapsed := time.Since(start)
			if r == 0 || elapsed < best {
				best = elapsed
			}
		}
		return best
	}

	// Warm up before timing.
	_ = measure(400)
	t800 := measure(800)
	t1600 := measure(1600)

	// Linear scaling predicts ~2x; allow generous headroom for CI/race jitter
	// while still catching quadratic (~4x+) regressions.
	ratio := float64(t1600) / float64(max(t800, time.Nanosecond))
	assert.Less(t, ratio, 3.5, "1600 locals (%v) vs 800 locals (%v), ratio %.2f", t1600, t800, ratio)
}
