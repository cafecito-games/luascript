package ast

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/internal/token"
)

func TestNewNumberDecimalOverflowPromotesToFloat(t *testing.T) {
	intCases := []struct {
		literal string
		tp      token.Type
		want    uint64
	}{
		{"0", token.NUMDEC, 0},
		{"9223372036854775807", token.NUMDEC, math.MaxInt64},
		{"0x8000000000000000", token.NUMHEX, 1 << 63},
		{"0xffffffffffffffff", token.NUMHEX, math.MaxUint64},
		{"0x10000000000000000", token.NUMHEX, 0},
	}
	for _, tc := range intCases {
		node, err := NewNumber(&token.Token{Type: tc.tp, Lit: []byte(tc.literal)})
		require.NoError(t, err, tc.literal)
		intNode, ok := node.(Int)
		require.True(t, ok, "expected Int for %s, got %T", tc.literal, node)
		assert.Equal(t, tc.want, intNode.Val, tc.literal)
	}

	floatCases := []struct {
		literal string
		want    float64
	}{
		{"9223372036854775808", 9223372036854775808.0},
		{"18446744073709551615", 18446744073709551615.0},
		{"18446744073709551616", 18446744073709551616.0},
	}
	for _, tc := range floatCases {
		node, err := NewNumber(&token.Token{Type: token.NUMDEC, Lit: []byte(tc.literal)})
		require.NoError(t, err, tc.literal)
		floatNode, ok := node.(Float)
		require.True(t, ok, "expected Float for %s, got %T", tc.literal, node)
		assert.Equal(t, math.Float64bits(tc.want), math.Float64bits(floatNode.Val), tc.literal)
	}
}

func TestNewStringFastAndEscapedPaths(t *testing.T) {
	cases := []struct {
		literal string
		want    string
	}{
		{`""`, ""},
		{`"hello world"`, "hello world"},
		{`'plain utf-8 café'`, "plain utf-8 café"},
		{`"line1\nline2"`, "line1\nline2"},
		{`"\a\b\f\n\r\t\v\\\"\'"`, "\a\b\f\n\r\t\v\\\"'"},
		{"\"a\\\nb\"", "a\nb"},
		{"\"a\\\r\nb\"", "a\nb"},
		{"\"a\\\n\rb\"", "a\nb"},
		{"\"a\\\rb\"", "a\nb"},
		{`"\x00\x41\xff\xFF"`, "\x00A\xff\xff"},
		{`"\0\65\255\0651"`, "\x00A\xffA1"},
		{`"\u{0}\u{42}\u{000000000043}\u{1F600}"`, "\x00BC😀"},
		{`"\u{7fffffff}"`, "\xfd\xbf\xbf\xbf\xbf\xbf"},
		{`"\x41\65\u{42}"`, "AAB"},
		{"\"a\\z  \n\t\v\fb\"", "ab"},
		{"\"a\\z\"", "a"},
	}
	for _, tc := range cases {
		node, err := NewString(&token.Token{Type: token.STRING, Lit: []byte(tc.literal)})
		require.NoError(t, err, tc.literal)
		assert.Equal(t, tc.want, string(node.Val), tc.literal)
	}

	errCases := []struct {
		literal string
		substr  string
	}{
		{`"\256"`, `decimal escape sequence out of range near '\256'`},
		{`"\999"`, `decimal escape sequence out of range near '\999'`},
		{`"\u{80000000}"`, `unicode escape sequence out of range near '\u{80000000}'`},
		{`"\u{100000000000000000}"`, `unicode escape sequence out of range near '\u{100000000000000000}'`},
	}
	for _, tc := range errCases {
		_, err := NewString(&token.Token{Type: token.STRING, Lit: []byte(tc.literal)})
		require.Error(t, err, tc.literal)
		assert.Contains(t, err.Error(), tc.substr, tc.literal)
	}
}

func TestNewFunctionStatPreservesMethodVarargName(t *testing.T) {
	varargName := Name{Val: "args"}
	fx := NewFunction(
		nil, nil,
		NewParList([]Name{{Val: "a"}}, true, &varargName),
		BlockStat{},
	)
	assign := NewFunctionStat(Name{Val: "obj"}, Name{Val: "foo"}, fx)
	require.Len(t, assign.Src, 1)
	fn, ok := assign.Src[0].(Function)
	require.True(t, ok)
	assert.True(t, fn.HasDots)
	require.NotNil(t, fn.VarargName)
	assert.Equal(t, "args", fn.VarargName.Val)
	require.Len(t, fn.Params, 2)
	assert.Equal(t, "self", fn.Params[0].Val)
	assert.Equal(t, "a", fn.Params[1].Val)
}

func TestBEtcIsNotTailExp(t *testing.T) {
	etc := Etc{}
	bracketed := etc.InBrackets()
	var exp ExpNode = bracketed
	_, isTail := exp.(TailExpNode)
	assert.False(t, isTail)
}
