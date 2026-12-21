package analysis

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A block indents its statements however many brackets open and close on
// the line that opens it, and a bracket that lent its level to a later
// opener of its line has it back once that opener closes on the same line.
func TestFormatKeepsTheLevelOfAnOpenerSharedOnItsLine(t *testing.T) {
	cases := []struct {
		name, source, want string
	}{
		{"a call on the line of do", "do work()\nnextTask()\nend", "do work()\n\tnextTask()\nend"},
		{"a table on the line of then", "if ready then use({})\nmore()\nend", "if ready then use({})\n\tmore()\nend"},
		{"a function header with a call after it", "function a() b()\nc()\nend", "function a() b()\n\tc()\nend"},
		{"an inner call closed on its line", "foo(bar(1),\nx)", "foo(bar(1),\n\tx)"},
		{"an inner function closed on its line", "foo(function() return 1 end,\nx)", "foo(function() return 1 end,\n\tx)"},
		{"an inner table closed on its line", "foo({1}, {\n2\n})", "foo({1}, {\n\t2\n})"},
		{"a bracket left open on the line of do", "do work(\nx)\nnextTask()\nend", "do work(\n\t\tx)\n\tnextTask()\nend"},
		{"a function argument that spans lines", "call(function()\nbody()\nend)", "call(function()\n\tbody()\nend)"},
		{"arguments after a function that spans lines", "call(function()\nbody()\nend, {\nx\n})", "call(function()\n\tbody()\nend, {\n\tx\n})"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			assert.Equal(t, testCase.want, formatted(t, testCase.source, tabs))
			assert.Equal(t, testCase.want, formatted(t, testCase.want, tabs))
			requireSafeFormat(t, testCase.source, false, true)
		})
	}
}

// A carriage return and a line feed with only whitespace between them are
// two line breaks. Removing the whitespace would make them one.
func TestFormatNeverJoinsTwoLineBreaksIntoOne(t *testing.T) {
	for _, source := range []string{
		"local a = 1\r  \nreturn a",
		"local a = 1  \r\t\n\t\r \nreturn a\r \n",
		"do\r \nlocal a = 1 \r\t\nend",
		"-- note\r \nreturn 1",
		"return 1\r \n",
		"local a = 1\n \rreturn a",
		"local a = 1\n\r \nreturn a",
		"local a = 1\r\n \r\nreturn a",
		"local a = 1\n\r\n \r \n\n \rreturn a",
	} {
		result := formatted(t, source, tabs)
		before, err := NewSourceMap([]byte(source))
		require.NoError(t, err)
		after, err := NewSourceMap([]byte(result))
		require.NoError(t, err)
		assert.Equal(t, before.End().Line, after.End().Line, "%q became %q", source, result)
		assert.Equal(t, strings.Count(source, "\r"), strings.Count(result, "\r"))
		requireSafeFormat(t, source, false, true)
	}
	assert.Equal(t, "local a = 1\r \nreturn a", formatted(t, "local a = 1\r \nreturn a", tabs), "the whitespace that keeps the breaks apart stays")
	assert.Equal(t, "local a = 1\r\nreturn a", formatted(t, "local a = 1  \r\nreturn a", tabs))
	assert.Equal(t, "do\r\n\r\nend", formatted(t, "do\r\n \t\r\nend", tabs), "a blank line between two CRLF breaks is emptied")
}

// The line a break starts is indented as Format indents it, which counts
// the continuation lines above the cursor.
func TestALineBreakIndentsLikeFormatAfterContinuationLines(t *testing.T) {
	cases := []struct {
		name, marked string
	}{
		{"a table that opens on a continuation line", "local t =\n\t{\n▮\n\t}"},
		{"a call that opens on a continuation line", "local value = first +\n\tsecond(\n▮\n\t)"},
		{"a function on a continuation line", "local handler =\n\tfunction()\n▮\n\tend"},
		{"a continuation after a comment that starts its line", "local t =\n\t--[[ note ]] {\n▮\n\t}"},
		{"a second continuation line", "local total = first +\n\tsecond +\n▮"},
		{"inside a block after a continued statement", "do\n\tlocal t =\n\t\t{\n▮\n\t\t}\nend"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			offset := strings.Index(testCase.marked, cursorMarker)
			source := testCase.marked[:offset] + testCase.marked[offset+len(cursorMarker):]
			// A statement or an element on the cursor's line makes it a
			// line Format indents.
			filled := source[:offset] + "x()" + source[offset:]
			wanted := formatted(t, filled, tabs)
			result, _ := typed(t, testCase.marked, tabs)
			line := strings.Count(source[:offset], "\n")
			wantedLine := strings.Split(wanted, "\n")[line]
			wantedIndent := wantedLine[:len(wantedLine)-len(strings.TrimLeft(wantedLine, "\t"))]
			gotLine := strings.Split(result, "\n")[line]
			assert.Equal(t, wantedIndent, gotLine[:len(gotLine)-len(strings.TrimLeft(gotLine, "\t"))], "Format gives %q", wanted)
			assert.NotEmpty(t, wantedIndent)
		})
	}
}

// A keyword that ends a body without closing its construct, as "until"
// does for "do", leaves that construct open, and what is open does not
// fold.
func TestFoldingRangesNeedTheKeywordThatClosesTheirConstruct(t *testing.T) {
	for source, want := range map[string][]string{
		"do\n  work()\nuntil true":                                 {},
		"while busy do\n  work()\nuntil true":                      {},
		"function a()\n  work()\nuntil true":                       {},
		"if ready then\n  work()\nuntil true":                      {},
		"repeat\n  work()\nend":                                    {},
		"for index = 1, 2 do\n  work()\nelse\n  rest()\nend":       {},
		"repeat\n  work()\nuntil true":                             {"0-1"},
		"if a then\n  b()\nelseif c then\n  d()\nelse\n  e()\nend": {"0-1", "2-3", "4-5"},
	} {
		assert.Equal(t, want, folds(mustParseSyntax(t, source)), source)
	}
}

// A chain of ranges deeper than the limit is refused with the limit, not
// shortened.
func TestSelectionRangesRefuseAChainDeeperThanTheLimit(t *testing.T) {
	source := "return " + strings.Repeat("a + ", 3*MaxSelectionRangeDepth) + "a"
	snapshot := mustParseSyntax(t, source)
	ranges, err := snapshot.SelectionRanges([]int{len(source), len("return ")})
	var tooDeep *SelectionTooDeepError
	require.ErrorAs(t, err, &tooDeep)
	assert.Nil(t, ranges)
	assert.Equal(t, MaxSelectionRangeDepth, tooDeep.Limit)
	assert.Equal(t, 3*MaxSelectionRangeDepth+2, tooDeep.Actual)
	assert.Equal(t, len("return "), tooDeep.Offset)
	assert.Equal(t, "the selection at byte offset 7 nests 386 ranges deep, over the limit of 128", err.Error())

	// The end of the source touches the last operand, which every
	// operation of the chain ends with and none but the outermost holds.
	shallow, err := snapshot.SelectionRanges([]int{0})
	require.NoError(t, err)
	require.Len(t, shallow, 1)

	fitting := "return " + strings.Repeat("a + ", MaxSelectionRangeDepth-2) + "a"
	chain := selections(t, mustParseSyntax(t, fitting), len("return "))
	require.Len(t, chain, MaxSelectionRangeDepth, "a chain of exactly the limit is answered whole")
	for index := range MaxSelectionRangeDepth - 1 {
		assert.Equal(t, strings.Repeat("a + ", index)+"a", chain[index])
	}
}
