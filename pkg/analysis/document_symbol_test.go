package analysis

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// outlineOf renders an outline as indented "name | detail | kind" lines.
func outlineOf(symbols []DocumentSymbol) []string {
	var lines []string
	var render func(symbols []DocumentSymbol, indent string)
	render = func(symbols []DocumentSymbol, indent string) {
		for _, symbol := range symbols {
			kind := "function"
			if symbol.Kind == SymbolKindMethod {
				kind = "method"
			}
			lines = append(lines, indent+symbol.Name+" | "+symbol.Detail+" | "+kind)
			render(symbol.Children, indent+"  ")
		}
	}
	render(symbols, "")
	return lines
}

func spanRange(line, start, endLine, end int) Range {
	return Range{Start: Position{Line: line, Character: start}, End: Position{Line: endLine, Character: end}}
}

func TestDocumentSymbolsOutlineEntriesAndLocalFunctions(t *testing.T) {
	source := strings.Join([]string{
		"local npc = { on_notice = function(ctx) end }",
		"local function helper(bag, ...)",
		"  local function inner() end",
		"  return function() local function deep() end end",
		"end",
		"local run <const> = function(first) end",
		"function npc.on_option_chosen(ctx, option)",
		"  helper(ctx.player.bag)",
		"  return pages.thanks",
		"end",
		"function npc:tick(delta) end",
		"npc.late = function() end",
		"return npc",
	}, "\n")
	view, _ := analyzeSource(t, exampleContext(t), source)
	symbols := view.DocumentSymbols()

	assert.Equal(t, []string{
		"on_notice | entry on_notice (ctx) | function",
		"helper | (bag, ...) | function",
		"  inner | () | function",
		// A named function inside an anonymous one belongs to the nearest
		// named function around it.
		"  deep | () | function",
		"run | (first) | function",
		"npc.on_option_chosen | entry on_option_chosen (ctx, option) | function",
		"npc:tick | (delta) | method",
		"npc.late | () | function",
	}, outlineOf(symbols))

	// A function stored under a name covers that name, so the selection is
	// inside the range, and an attribute is not part of the name.
	assert.Equal(t, spanRange(0, 14, 0, 43), symbols[0].Range)
	assert.Equal(t, cursorRange(0, 14, 23), symbols[0].SelectionRange)
	assert.Equal(t, spanRange(1, 0, 4, 3), symbols[1].Range)
	assert.Equal(t, cursorRange(1, 15, 21), symbols[1].SelectionRange)
	assert.Equal(t, spanRange(5, 6, 5, 39), symbols[2].Range)
	assert.Equal(t, cursorRange(5, 6, 9), symbols[2].SelectionRange)
	assert.Equal(t, cursorRange(6, 13, 29), symbols[3].SelectionRange)
	assert.Equal(t, cursorRange(10, 13, 17), symbols[4].SelectionRange)
	assert.Equal(t, cursorRange(11, 4, 8), symbols[5].SelectionRange)
	assert.Equal(t, []string{"on_notice"}, symbols[0].Entries)
	assert.Empty(t, symbols[1].Entries)

	encoded, err := json.Marshal(symbols[1].Children[0])
	require.NoError(t, err)
	assert.JSONEq(t, `{"name":"inner","detail":"()","kind":12,
		"range":{"start":{"line":2,"character":2},"end":{"line":2,"character":28}},
		"selectionRange":{"start":{"line":2,"character":17},"end":{"line":2,"character":22}}}`, string(encoded))
}

func TestDocumentSymbolsOfIncompleteSource(t *testing.T) {
	// A statement is unfinished, the entry lacks its end and the last
	// function has no name yet.
	source := "local npc = {}\nlocal function helper(bag)\n  return bag:take(items.pelt, 1)\nend\n" +
		"function npc.on_notice(ctx)\n  local function inner() end\n  ctx.player.\nfunction npc.\nreturn npc"
	view, _ := analyzeSource(t, exampleContext(t), source)
	require.False(t, view.Syntax().Complete())
	symbols := view.DocumentSymbols()
	assert.Equal(t, []string{
		"helper | (bag) | function",
		"npc.on_notice | entry on_notice (ctx) | function",
		"  inner | () | function",
	}, outlineOf(symbols))
	assert.Equal(t, spanRange(4, 0, 8, 10), symbols[1].Range, "an unterminated function reaches as far as its body was recovered")

	// Every selection lies inside its range, whatever was recovered.
	var check func(symbols []DocumentSymbol)
	check = func(symbols []DocumentSymbol) {
		for _, symbol := range symbols {
			assert.NotEmpty(t, symbol.Name)
			assert.True(t, !positionBefore(symbol.SelectionRange.Start, symbol.Range.Start) &&
				!positionBefore(symbol.Range.End, symbol.SelectionRange.End), "%s", symbol.Name)
			check(symbol.Children)
		}
	}
	check(symbols)

	again, _ := analyzeSource(t, exampleContext(t), source)
	assert.Equal(t, symbols, again.DocumentSymbols())
}

func positionBefore(left, right Position) bool {
	return left.Line < right.Line || (left.Line == right.Line && left.Character < right.Character)
}

func TestDocumentSymbolsEncodeAsAnArrayWhenEmpty(t *testing.T) {
	for _, source := range []string{"", "return 1", "local value = (function() end)()"} {
		view, _ := analyzeSource(t, exampleContext(t), source)
		encoded, err := json.Marshal(view.DocumentSymbols())
		require.NoError(t, err)
		assert.Equal(t, "[]", string(encoded), "%q", source)
	}
}

func TestDocumentSymbolsOutlineFunctionsStoredUnderStringKeys(t *testing.T) {
	source := strings.Join([]string{
		"local hooks = {}",
		`hooks["on_option_chosen"] = function(context, choice) end`,
		`hooks['helper'] = function() end`,
		`local key = "on_notice"`,
		`local other = { ["listed"] = function(first) end, [key] = function() end }`,
		"other[key] = function(context) end",
		"other[1] = function() end",
		`other["a" .. "b"] = function() end`,
		`other["escaped\\n"] = function() end`,
		"other[ [[long]] ] = function() end",
		"return hooks",
	}, "\n")
	view, _ := analyzeSource(t, exampleContext(t), source)
	require.Equal(t, EntryBound, view.Module().Entries[1].Status)
	symbols := view.DocumentSymbols()
	// A computed key names nothing the outline could show.
	assert.Equal(t, []string{
		`hooks["on_option_chosen"] | entry on_option_chosen (context, choice) | function`,
		`hooks['helper'] | () | function`,
		`listed | (first) | function`,
	}, outlineOf(symbols))
	assert.Equal(t, spanRange(1, 0, 1, 57), symbols[0].Range)
	assert.Equal(t, cursorRange(1, 7, 23), symbols[0].SelectionRange, "the selection is the key without its quotes")
	assert.Equal(t, []string{"on_option_chosen"}, symbols[0].Entries)
	assert.Equal(t, cursorRange(2, 7, 13), symbols[1].SelectionRange)
	assert.Equal(t, spanRange(4, 16, 4, 48), symbols[2].Range)
	assert.Equal(t, cursorRange(4, 18, 24), symbols[2].SelectionRange)
}

func TestDocumentSymbolsLeaveOutAMethodWithoutItsName(t *testing.T) {
	for _, source := range []string{
		"local npc = {}\nfunction npc:",
		"local npc = {}\nfunction npc:\nreturn npc",
		"local npc = {}\nfunction npc:(delta) end\nreturn npc",
		"local npc = {}\nfunction npc.inner:",
	} {
		view, _ := analyzeSource(t, exampleContext(t), source)
		require.False(t, view.Syntax().Complete(), "%q", source)
		assert.Empty(t, view.DocumentSymbols(), "%q", source)
	}
}
