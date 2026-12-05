package compiler_test

import (
	"errors"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/internal/astcomp"
	"github.com/cafecito-games/luascript/internal/compiler"
	"github.com/cafecito-games/luascript/internal/ir"
	"github.com/cafecito-games/luascript/internal/ircomp"
	"github.com/cafecito-games/luascript/internal/parsing"
	"github.com/cafecito-games/luascript/internal/runtime"
	"github.com/cafecito-games/luascript/internal/scanner"
)

func TestCompileHugeFunctionReturnsLimitError(t *testing.T) {
	var builder strings.Builder
	builder.WriteString("local a, x = true, 0\n")
	builder.WriteString("if a then\n")
	for range 17000 {
		builder.WriteString("x = x + 1\n")
	}
	builder.WriteString("end\nreturn x\n")

	var compiled *compiler.Unit
	var err error
	require.NotPanics(t, func() {
		compiled, err = compiler.Compile("jumpbig.lua", []byte(builder.String()), compiler.Options{})
	})
	require.Nil(t, compiled)
	require.Error(t, err)

	var compileErr *compiler.Error
	require.ErrorAs(t, err, &compileErr)
	require.ErrorIs(t, err, ircomp.ErrJumpOffsetOutOfRange)
	assert.Contains(t, compileErr.Message, "32767")
}

func TestCompilePipelinesAgree(t *testing.T) {
	corpus := []struct {
		name   string
		source string
	}{
		{
			name:   "arithmetic_and_locals",
			source: "local a, b = 10, 20; return a + b * 2",
		},
		{
			name: "loops_and_hoisting",
			source: `
local sum = 0
for i = 1, 50 do
	sum = sum + 1 + 2
end
return sum
`,
		},
		{
			name: "closures_and_cells",
			source: `
local x = 1
local function inc(d)
	x = x + d
	return x
end
return inc(5) + inc(3)
`,
		},
		{
			name: "branches_and_gotos",
			source: `
local n = 0
::again::
n = n + 1
if n < 5 then goto again end
return n
`,
		},
	}

	rt := runtime.New(nil)
	for _, tc := range corpus {
		t.Run(tc.name, func(t *testing.T) {
			unitA, err := compiler.Compile(tc.name, []byte(tc.source), compiler.Options{})
			require.NoError(t, err)

			unitB, _, err := rt.CompileLuaChunk(tc.name, []byte(tc.source))
			require.NoError(t, err)

			assert.Equal(t, unitA.Code.Code, unitB.Code)
			assert.Equal(t, unitA.Code.Lines, unitB.Lines)
			assert.Equal(t, unitA.Code.Constants, unitB.Constants)
		})
	}
}

func TestCompileUnitRecoversPassPanic(t *testing.T) {
	lexer := scanner.New("panic.lua", []byte("local x = 1; return x + 2"))
	block, err := parsing.ParseChunk(lexer)
	require.NoError(t, err)

	mainIndex, constants, err := astcomp.CompileLuaChunk("panic.lua", block)
	require.NoError(t, err)

	sentinel := errors.New("synthetic pass panic")
	panickingPass := func(c ir.Code) ir.Code {
		panic(sentinel)
	}

	var unit any
	require.NotPanics(t, func() {
		unit, err = ircomp.CompileUnitWithPasses("panic.lua", mainIndex, constants, []ir.Pass{panickingPass}, nil)
	})
	assert.Nil(t, unit)
	require.Error(t, err)
	assert.ErrorIs(t, err, sentinel)
}

func TestDocReferencesExist(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)
	internalDir := filepath.Join(repoRoot, "internal")

	docRefPattern := regexp.MustCompile(`\b(?:[A-Za-z0-9_.-]+/)*[A-Za-z0-9_.-]+\.md\b`)
	fset := token.NewFileSet()

	err = filepath.WalkDir(internalDir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		file, parseErr := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if parseErr != nil {
			return parseErr
		}
		for _, group := range file.Comments {
			for _, comment := range group.List {
				for _, match := range docRefPattern.FindAllString(comment.Text, -1) {
					target := filepath.Join(repoRoot, match)
					if _, statErr := os.Stat(target); statErr != nil {
						relPath, _ := filepath.Rel(repoRoot, path)
						pos := fset.Position(comment.Pos())
						t.Errorf("%s:%d references missing doc %q", relPath, pos.Line, match)
					}
				}
			}
		}
		return nil
	})
	require.NoError(t, err)
}

const smallBenchmarkScript = `
local state = { hp = 100, ammo = 12, target = true }
local function score(s)
	if not s.target then return 0 end
	if s.hp < 20 then return -1 end
	local bonus = 0
	for i = 1, 4 do
		bonus = bonus + i * 2
	end
	if s.ammo > 0 then
		return s.hp + bonus + s.ammo
	end
	return s.hp - 10
end
return score(state)
`

func BenchmarkCompileSmall(b *testing.B) {
	src := []byte(smallBenchmarkScript)
	b.SetBytes(int64(len(src)))
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, err := compiler.Compile("small.lua", src, compiler.Options{}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCompileManyBlocks(b *testing.B) {
	var builder strings.Builder
	builder.WriteString("local x = 0\n")
	for i := range 200 {
		builder.WriteString("if x == ")
		builder.WriteString(strings.Repeat("1", 1))
		builder.WriteString(" then x = x + 1 else x = x + 2 end\n")
		_ = i
	}
	builder.WriteString("return x\n")
	src := []byte(builder.String())
	b.SetBytes(int64(len(src)))
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, err := compiler.Compile("many_blocks.lua", src, compiler.Options{}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCompileLoopWithConstants(b *testing.B) {
	src := []byte(`
local acc = 0
for i = 1, 100 do
	for j = 1, 10 do
		acc = acc + i * 3 + j * 7 + 42 - 13
	end
end
return acc
`)
	b.SetBytes(int64(len(src)))
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, err := compiler.Compile("loop_consts.lua", src, compiler.Options{}); err != nil {
			b.Fatal(err)
		}
	}
}
