package parsing

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/internal/scanner"
)

func parseChunkSource(src string) error {
	s := scanner.New("test.lua", []byte(src))
	_, err := ParseChunk(s)
	return err
}

func TestFlatChainsDoNotExhaustSyntaxLevels(t *testing.T) {
	validCases := []struct {
		name string
		src  string
	}{
		{
			name: "2000-term addition chain",
			src:  "local x = " + strings.Repeat("1+", 2000) + "1",
		},
		{
			name: "2000-link field chain",
			src:  "local x = " + strings.Repeat("a.", 2000) + "a",
		},
		{
			name: "2000 chained calls",
			src:  "f" + strings.Repeat("()", 2000),
		},
	}
	for _, tc := range validCases {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, parseChunkSource(tc.src))
		})
	}

	nestedCases := []struct {
		name string
		src  string
	}{
		{
			name: "500 nested parentheses",
			src:  "local x = " + strings.Repeat("(", 500) + "1" + strings.Repeat(")", 500),
		},
		{
			name: "500 right-associative concat ops",
			src:  "local x = " + strings.Repeat("'a'..", 500) + "'a'",
		},
		{
			name: "500 right-associative power ops",
			src:  "local x = " + strings.Repeat("2^", 500) + "2",
		},
	}
	for _, tc := range nestedCases {
		t.Run(tc.name, func(t *testing.T) {
			err := parseChunkSource(tc.src)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "too many syntax levels")
		})
	}
}

func TestParseErrorTruncationAndSingleNear(t *testing.T) {
	longCases := []struct {
		name string
		src  string
	}{
		{
			name: "16KB unterminated long string",
			src:  "return [[" + strings.Repeat("x", 16000),
		},
		{
			name: "16KB unicode escape",
			src:  `return "\u{` + strings.Repeat("f", 16000) + `}"`,
		},
		{
			name: "5000 zero escapes with bad escape",
			src:  `return "` + strings.Repeat(`\0`, 5000) + `\400"`,
		},
	}
	for _, tc := range longCases {
		t.Run(tc.name, func(t *testing.T) {
			err := parseChunkSource(tc.src)
			require.Error(t, err)
			assert.Less(t, len(err.Error()), 256, "error message too long: %s", err.Error())
		})
	}

	err := parseChunkSource(`return "\400"`)
	require.Error(t, err)
	assert.Equal(t, `1:8: decimal escape too large near '"\400"'`, err.Error())
	assert.Equal(t, 1, strings.Count(err.Error(), " near "))
}

func TestNoDoubleExpectedInParserErrors(t *testing.T) {
	exactCases := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "parenthesized assignment target",
			src:  "a, (b) = 1, 2",
			want: "1:8: expected variable near '='",
		},
		{
			name: "chained method without arguments",
			src:  "a:b:c()",
			want: "1:4: expected function arguments near ':'",
		},
	}
	for _, tc := range exactCases {
		t.Run(tc.name, func(t *testing.T) {
			err := parseChunkSource(tc.src)
			require.Error(t, err)
			assert.Equal(t, tc.want, err.Error())
		})
	}

	invalidSnippets := []string{
		"a, (b) = 1, 2",
		"a:b:c()",
		"local = 1",
		"if true end",
		"for i = 1 do end",
		"function (a,) end",
	}
	for _, src := range invalidSnippets {
		err := parseChunkSource(src)
		require.Error(t, err, src)
		assert.NotContains(t, err.Error(), "expected expected", src)
	}
}

func TestUnterminatedConstructIncludesOpeningHint(t *testing.T) {
	cases := []struct {
		name     string
		src      string
		wantHint string
	}{
		{
			name:     "local function",
			src:      "local function f()\n  return 1\n",
			wantHint: "expected 'end' (to close 'function' at line 1) near <eof>",
		},
		{
			name:     "global function",
			src:      "function f()\n  return 1\n",
			wantHint: "expected 'end' (to close 'function' at line 1) near <eof>",
		},
		{
			name:     "anonymous function",
			src:      "local f = function()\n  return 1\n",
			wantHint: "expected 'end' (to close 'function' at line 1) near <eof>",
		},
		{
			name:     "if without end",
			src:      "if true then\n  x = 1\n",
			wantHint: "expected 'end' (to close 'if' at line 1) near <eof>",
		},
		{
			name:     "if else without end",
			src:      "if true then\n  x = 1\nelse\n  x = 2\n",
			wantHint: "expected 'end' (to close 'if' at line 1) near <eof>",
		},
		{
			name:     "numeric for",
			src:      "for i = 1, 10 do\n  x = i\n",
			wantHint: "expected 'end' (to close 'for' at line 1) near <eof>",
		},
		{
			name:     "generic for",
			src:      "for k, v in pairs(t) do\n  x = k\n",
			wantHint: "expected 'end' (to close 'for' at line 1) near <eof>",
		},
		{
			name:     "while",
			src:      "while true do\n  do\n    x = 1\n  end\n",
			wantHint: "expected 'end' (to close 'while' at line 1) near <eof>",
		},
		{
			name:     "do block",
			src:      "local a = 1\ndo\n  a = 2\n",
			wantHint: "expected 'end' (to close 'do' at line 2) near <eof>",
		},
		{
			name:     "repeat block",
			src:      "repeat\n  x = 1\n",
			wantHint: "expected 'until' (to close 'repeat' at line 1) near <eof>",
		},
		{
			name:     "table constructor",
			src:      "local t = {\n  1,\n",
			wantHint: "expected '}' (to close '{' at line 1) near <eof>",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := parseChunkSource(tc.src)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantHint)
		})
	}
}

func TestUnfinishedLongBracketParseErrors(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "unfinished long comment",
			src:  "--[[ x\n",
			want: "2:1: unfinished long comment (starting at line 1) near <eof>",
		},
		{
			name: "unfinished long string",
			src:  "return [[\n\n",
			want: "3:1: unfinished long string (starting at line 1) near <eof>",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := parseChunkSource(tc.src)
			require.Error(t, err)
			assert.Equal(t, tc.want, err.Error())
		})
	}
}
