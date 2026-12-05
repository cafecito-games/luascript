package compiler_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/internal/compiler"
)

func TestCompileBasicChunk(t *testing.T) {
	source := []byte(`
		return function(ctx, args)
			if ctx.distance > args.max_distance then
				return "failure"
			end
			return "running"
		end
	`)

	unit, err := compiler.Compile("retreat.lua", source, compiler.Options{})
	require.NoError(t, err)
	require.NotNil(t, unit)
	assert.Equal(t, "retreat.lua", unit.Name)
	assert.Equal(t, len(source), unit.SourceSize)
	require.NotNil(t, unit.Code)
	assert.NotEmpty(t, unit.Code.Code)
}

func TestCompileEmptyLongStringDoesNotPanic(t *testing.T) {
	unit, err := compiler.Compile("longstr.lua", []byte(`return [[]]`), compiler.Options{})
	require.NoError(t, err)
	require.NotNil(t, unit)
}

func TestCompileDeepFunctionDotChainReturnsError(t *testing.T) {
	source := "function a" + strings.Repeat(".b", 500) + "() end"
	unit, err := compiler.Compile("deep.lua", []byte(source), compiler.Options{})
	assert.Nil(t, unit)
	require.Error(t, err)
}

func TestCompileTooManyVarargAssignTargetsReturnsError(t *testing.T) {
	lhs := strings.Repeat("a,", 260) + "a"
	source := "local a; " + lhs + " = f()"
	unit, err := compiler.Compile("manylhs.lua", []byte(source), compiler.Options{})
	assert.Nil(t, unit)
	require.Error(t, err)

	var compileErr *compiler.Error
	require.ErrorAs(t, err, &compileErr)
	assert.Equal(t, "manylhs.lua", compileErr.ChunkName)
}

func TestCompileSyntaxErrorIncludesLocation(t *testing.T) {
	unit, err := compiler.Compile("bad.lua", []byte("local x = 1\nlocal y = )"), compiler.Options{})
	assert.Nil(t, unit)
	require.Error(t, err)

	var compileErr *compiler.Error
	require.ErrorAs(t, err, &compileErr)
	assert.Equal(t, "bad.lua", compileErr.ChunkName)
	assert.Equal(t, 2, compileErr.Line)
}

func TestCompileErrorPreservesLineAndColumn(t *testing.T) {
	cases := []struct {
		name     string
		source   string
		wantLine int
		wantCol  int
		substr   string
	}{
		{
			name:     "astcomp ellipsis outside vararg",
			source:   "local function f()\n  return ...\nend",
			wantLine: 2,
			wantCol:  10,
			substr:   "outside a vararg function",
		},
		{
			name:     "astcomp undeclared global",
			source:   "global known\nlocal x = missing",
			wantLine: 2,
			wantCol:  11,
			substr:   "undeclared global",
		},
		{
			name:     "astcomp const reassignment",
			source:   "local<const> x = 1\nx = 2",
			wantLine: 2,
			wantCol:  1,
			substr:   "const",
		},
		{
			name:     "string decimal escape out of range",
			source:   "local a = 1\nlocal s = \"\\256\"",
			wantLine: 2,
			wantCol:  11,
			substr:   "decimal escape sequence out of range",
		},
		{
			name:     "string unicode escape out of range",
			source:   "local a = 1\nlocal s = \"\\u{80000000}\"",
			wantLine: 2,
			wantCol:  11,
			substr:   "unicode escape sequence out of range",
		},
		{
			name:     "string call arg escape out of range",
			source:   "local function f() end\nf \"\\256\"",
			wantLine: 2,
			wantCol:  3,
			substr:   "decimal escape sequence out of range",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			unit, err := compiler.Compile("diag.lua", []byte(tc.source), compiler.Options{})
			assert.Nil(t, unit)
			require.Error(t, err)

			var compileErr *compiler.Error
			require.ErrorAs(t, err, &compileErr)
			assert.Equal(t, "diag.lua", compileErr.ChunkName)
			assert.Equal(t, tc.wantLine, compileErr.Line)
			assert.Equal(t, tc.wantCol, compileErr.Column)
			assert.Contains(t, compileErr.Message, tc.substr)
			assert.Contains(t, compileErr.Error(), "diag.lua:")
		})
	}
}
