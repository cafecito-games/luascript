package analysis

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const scriptURI = "uzirworld-script:/wolf-hunt"

// rangeTexts renders ranges as "line:start-end text".
func rangeTexts(t testing.TB, view *SemanticView, ranges ...Range) []string {
	t.Helper()
	rendered := []string{}
	for _, protocolRange := range ranges {
		span, err := view.Syntax().SourceMap().RangeToSpan(protocolRange)
		require.NoError(t, err)
		text, err := view.Syntax().Text(span)
		require.NoError(t, err)
		rendered = append(rendered, strings.Join([]string{
			itoa(protocolRange.Start.Line), ":", itoa(protocolRange.Start.Character), "-", itoa(protocolRange.End.Character), " ", text,
		}, ""))
	}
	return rendered
}

func itoa(value int) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

func locationTexts(t testing.TB, view *SemanticView, locations []Location) []string {
	t.Helper()
	ranges := make([]Range, len(locations))
	for index, location := range locations {
		assert.Equal(t, scriptURI, location.URI)
		ranges[index] = location.Range
	}
	return rangeTexts(t, view, ranges...)
}

const shadowed = `local count = 1 -- count in a comment
local text = "count"
local function add(count)
  count = count + 1
  return count
end
do
  local count <const> = add(count)
  print(count, text.count)
end
count = count + add(count)
return count`

func TestDefinitionFindsTheDeclarationOfLocalsAndUpvalues(t *testing.T) {
	for marked, expected := range map[string]string{
		// The outer local, from a use after the inner scope closed.
		strings.Replace(shadowed, "count = count + add", "co▮unt = count + add", 1): "0:6-11 count",
		// The parameter shadows it inside the function.
		strings.Replace(shadowed, "return count\nend", "return count▮\nend", 1): "2:19-24 count",
		// The initializer of the inner local still sees the outer one.
		strings.Replace(shadowed, "add(count)\n  print", "add(▮count)\n  print", 1): "0:6-11 count",
		// The inner local, whose declaring name excludes its attribute.
		strings.Replace(shadowed, "print(count", "print(▮count", 1): "7:8-13 count",
		// A declaration is its own definition.
		strings.Replace(shadowed, "local count <const>", "local ▮count <const>", 1): "7:8-13 count",
		// A local function, read as an upvalue or called.
		strings.Replace(shadowed, "= add(count)\n  print", "= ad▮d(count)\n  print", 1): "2:15-18 add",
	} {
		view, offset := analyzeSource(t, mustDefaultContext(t), marked)
		location, err := view.Definition(offset, scriptURI)
		require.NoError(t, err)
		require.NotNil(t, location, marked)
		assert.Equal(t, []string{expected}, locationTexts(t, view, []Location{*location}), marked)
	}

	upvalue := "local total = 0\nlocal function add(amount)\n  return function() total = to▮tal + amount end\nend"
	view, offset := analyzeSource(t, mustDefaultContext(t), upvalue)
	location, err := view.Definition(offset, scriptURI)
	require.NoError(t, err)
	require.NotNil(t, location)
	assert.Equal(t, []string{"0:6-11 total"}, locationTexts(t, view, []Location{*location}))
	encoded, err := json.Marshal(location)
	require.NoError(t, err)
	assert.JSONEq(t, `{"uri":"uzirworld-script:/wolf-hunt","range":{"start":{"line":0,"character":6},"end":{"line":0,"character":11}}}`, string(encoded))
}

func TestDefinitionIsNullForWhatTheDocumentDoesNotDeclare(t *testing.T) {
	for name, marked := range map[string]string{
		"a host global":    optionHook("return pa▮ges.thanks"),
		"a symbol":         optionHook("return pages.tha▮nks"),
		"a host member":    optionHook("return ctx.pla▮yer"),
		"a builtin":        optionHook("return ma▮th.pi"),
		"a script global":  "counter = 1\nreturn cou▮nter",
		"an unknown name":  "return mys▮tery",
		"an implicit self": "local npc = {}\nfunction npc:tick() return se▮lf end",
		"a keyword":        "ret▮urn 1",
		"a string":         "local count = 1\nreturn \"cou▮nt\"",
		"a comment":        "local count = 1 -- cou▮nt\nreturn count",
		"white space":      "local count = 1\n▮\nreturn count",
	} {
		view, offset := analyzeSource(t, exampleContext(t), marked)
		location, err := view.Definition(offset, scriptURI)
		require.NoError(t, err, name)
		assert.Nil(t, location, name)
		encoded, err := json.Marshal(location)
		require.NoError(t, err)
		assert.Equal(t, "null", string(encoded), name)
	}
}

func TestDefinitionFindsUniqueDocumentFieldsAndMethods(t *testing.T) {
	for _, example := range []struct {
		name, source, expected string
	}{
		{"colon declaration", "local t = {}\nfunction t:restock() end\nt:re▮stock()", "1:11-18 restock"},
		{"dot declaration", "local t = {}\nfunction t.restock() end\nt.restock▮()", "1:11-18 restock"},
		{"constructor field", "local t = { size = 1 }\nreturn t.▮size", "0:12-16 size"},
		{"assignment with unknown value", "local t = {}\nt.size = mystery\nreturn t.si▮ze", "1:2-6 size"},
		{"assignment at its defining name", "local t = {}\nt.si▮ze = 1", "1:2-6 size"},
		{"quoted constructor key", "local t = { ['stock level'] = 1 }\nreturn t[\"stock level▮\"]", "0:14-25 stock level"},
		{"quoted assignment after emoji and CRLF", "local t = {}\r\nlocal tag = \"📦\"; t['stock📦'] = 1\r\nreturn t[\"▮stock📦\"]", "1:21-28 stock📦"},
		{"stable alias", "local t = { size = 1 }\nlocal alias = t\nreturn alias.si▮ze", "0:12-16 size"},
		{"write through an alias", "local t = {}\nlocal alias = t\nalias.size = 1\nreturn t['si▮ze']", "2:6-10 size"},
		{"shadowed receiver", "local t = { size = 1 }\ndo\n  local t = {size = 2}\n  return t.si▮ze\nend", "2:13-17 size"},
		{"nested receiver", "local t = { nested = { size = 1 } }\nreturn t.nested.si▮ze", "0:23-27 size"},
		{"conditional read", "local t = {}; t.size = 1\nif ready then return t.si▮ze end", "0:16-20 size"},
		{"read inside a later-called closure", "local t = {}\nlocal function get() return t.si▮ze end\nt.size = 1\nreturn get()", "2:2-6 size"},
	} {
		t.Run(example.name, func(t *testing.T) {
			view, offset := analyzeSource(t, mustDefaultContext(t), example.source)
			location, err := view.Definition(offset, scriptURI)
			require.NoError(t, err)
			require.NotNil(t, location)
			assert.Equal(t, []string{example.expected}, locationTexts(t, view, []Location{*location}))
		})
	}
}

func TestDefinitionIsNullForUnprovenDocumentFields(t *testing.T) {
	for name, marked := range map[string]string{
		"ordinary string":          `local t = { size = 1 }; return "t.si▮ze"`,
		"comment":                  "local t = { size = 1 }; return 1 -- t.si▮ze",
		"unresolved receiver":      "local t = mystery; return t.si▮ze",
		"missing field":            "local t = {}; return t.si▮ze",
		"unrelated field":          "local t = { size = 1 }; local u = {}; return u.si▮ze",
		"conditional assignment":   "local t = {}; if ready then t.size = 1 end; return t.si▮ze",
		"conflicting assignment":   "local t = { size = 1 }; t['size'] = 2; return t.si▮ze",
		"computed assignment":      "local t = { size = 1 }; t[key] = 2; return t.si▮ze",
		"passed to unknown code":   "local t = { size = 1 }; local alias = t; mystery(alias); return t.si▮ze",
		"stored globally":          "local t = { size = 1 }; global_table = t; return t.si▮ze",
		"computed read":            "local t = { size = 1 }; return t['si▮' .. 'ze']",
		"escaped key":              `local t = { size = 1 }; return t["si▮\x7ae"]`,
		"long string key":          "local t = { size = 1 }; return t[ [[si▮ze]] ]",
		"read before assignment":   "local t = {}; local size = t.si▮ze; t.size = 1; return size",
		"read in an early closure": "local t = {}; local function get() return t.si▮ze end; get(); t.size = 1",
	} {
		t.Run(name, func(t *testing.T) {
			view, offset := analyzeSource(t, mustDefaultContext(t), marked)
			location, err := view.Definition(offset, scriptURI)
			require.NoError(t, err)
			assert.Nil(t, location)
		})
	}
}

func TestDefinitionOfQuotedFieldUsesTheNameEdges(t *testing.T) {
	const source = "local t = { size = 1 }\nreturn t [ 'size' ]"
	view, _ := analyzeSource(t, mustDefaultContext(t), source)
	key := strings.Index(source, "'size'")
	for _, offset := range []int{key - 2, key, key + 6, key + 7} {
		location, err := view.Definition(offset, scriptURI)
		require.NoError(t, err)
		assert.Nil(t, location, "offset %d", offset)
	}

	object := strings.Index(source, "return t") + len("return ")
	location, err := view.Definition(object, scriptURI)
	require.NoError(t, err)
	require.NotNil(t, location)
	assert.Equal(t, []string{"0:6-7 t"}, locationTexts(t, view, []Location{*location}))
}

func TestDefinitionIsNullForAnUntrustedDocumentTable(t *testing.T) {
	context := mustDefaultContext(t)
	const source = "local t = { size = 1 }; return t.size"
	for _, options := range []SemanticOptions{{MaxPasses: 1}, {MaxSteps: 1}} {
		snapshot, err := ParseSyntax([]byte(source), SyntaxOptions{})
		require.NoError(t, err)
		view, err := Analyze(snapshot, context, options)
		require.NoError(t, err)
		require.NotEmpty(t, view.Limits())
		location, err := view.Definition(strings.LastIndex(source, "size"), scriptURI)
		require.NoError(t, err)
		assert.Nil(t, location)
	}
}

func TestReferencesListOneBindingInSourceOrder(t *testing.T) {
	view, offset := analyzeSource(t, mustDefaultContext(t), strings.Replace(shadowed, "count = count + add", "co▮unt = count + add", 1))
	references, err := view.References(offset, ReferenceOptions{URI: scriptURI})
	require.NoError(t, err)
	// Neither the parameter, the inner local, the field, the string nor the
	// comment of the same spelling is a reference.
	assert.Equal(t, []string{"7:28-33 count", "10:0-5 count", "10:8-13 count", "10:20-25 count", "11:7-12 count"},
		locationTexts(t, view, references))

	withDeclaration, err := view.References(offset, ReferenceOptions{URI: scriptURI, IncludeDeclaration: true})
	require.NoError(t, err)
	assert.Equal(t, []string{"0:6-11 count", "7:28-33 count", "10:0-5 count", "10:8-13 count", "10:20-25 count", "11:7-12 count"},
		locationTexts(t, view, withDeclaration))

	// The same answer from the declaration and from any reference.
	fromDeclaration, _ := analyzeSource(t, mustDefaultContext(t), shadowed)
	again, err := fromDeclaration.References(strings.Index(shadowed, "count"), ReferenceOptions{URI: scriptURI, IncludeDeclaration: true})
	require.NoError(t, err)
	assert.Equal(t, withDeclaration, again)

	inner, innerOffset := analyzeSource(t, mustDefaultContext(t), strings.Replace(shadowed, "print(count", "print(▮count", 1))
	references, err = inner.References(innerOffset, ReferenceOptions{URI: scriptURI, IncludeDeclaration: true})
	require.NoError(t, err)
	assert.Equal(t, []string{"7:8-13 count", "8:8-13 count"}, locationTexts(t, inner, references))

	parameter, parameterOffset := analyzeSource(t, mustDefaultContext(t), strings.Replace(shadowed, "add(count)\n  count", "add(▮count)\n  count", 1))
	references, err = parameter.References(parameterOffset, ReferenceOptions{URI: scriptURI})
	require.NoError(t, err)
	assert.Equal(t, []string{"3:2-7 count", "3:10-15 count", "4:9-14 count"}, locationTexts(t, parameter, references))
}

func TestReferencesAreEmptyForWhatTheAnalysisCannotProve(t *testing.T) {
	for name, marked := range map[string]string{
		"a host member": optionHook("return ctx.pla▮yer"),
		"a builtin":     optionHook("return ma▮th.pi"),
		"a keyword":     "ret▮urn 1",
		"a comment":     "local count = 1 -- cou▮nt\nreturn count",
	} {
		view, offset := analyzeSource(t, exampleContext(t), marked)
		references, err := view.References(offset, ReferenceOptions{URI: scriptURI, IncludeDeclaration: true})
		require.NoError(t, err, name)
		encoded, err := json.Marshal(references)
		require.NoError(t, err)
		assert.Equal(t, "[]", string(encoded), name)
		highlights, err := view.DocumentHighlights(offset)
		require.NoError(t, err, name)
		encoded, err = json.Marshal(highlights)
		require.NoError(t, err)
		assert.Equal(t, "[]", string(encoded), name)
	}
}

func TestDocumentHighlightsMarkReadsAndWrites(t *testing.T) {
	source := "local total = 0\nlocal function add(amount)\n  total = total + amount\nend\nfunction add() end\nadd(total)"
	view, _ := analyzeSource(t, mustDefaultContext(t), source)
	highlights, err := view.DocumentHighlights(strings.Index(source, "total"))
	require.NoError(t, err)
	encoded, err := json.Marshal(highlights)
	require.NoError(t, err)
	assert.JSONEq(t, `[
		{"range":{"start":{"line":0,"character":6},"end":{"line":0,"character":11}},"kind":3},
		{"range":{"start":{"line":2,"character":2},"end":{"line":2,"character":7}},"kind":3},
		{"range":{"start":{"line":2,"character":10},"end":{"line":2,"character":15}},"kind":2},
		{"range":{"start":{"line":5,"character":4},"end":{"line":5,"character":9}},"kind":2}
	]`, string(encoded))

	// A function statement assigns the local it names.
	highlights, err = view.DocumentHighlights(strings.Index(source, "add"))
	require.NoError(t, err)
	kinds := make([]DocumentHighlightKind, len(highlights))
	for index, highlight := range highlights {
		kinds[index] = highlight.Kind
	}
	assert.Equal(t, []DocumentHighlightKind{HighlightWrite, HighlightWrite, HighlightRead}, kinds)
}

const labels = `local npc = {}
local mine = { pelt = 1 }
function npc.on_option_chosen(ctx, option)
  local stock = items
  ctx.player.bag:take(items.pelt, mine.pelt)
  ctx.player.bag:take(stock.pelt, 1) -- items.pelt
  local name = "items.pelt"
  local quest = ctx.player:quest(quests.pelt)
  if option == options.pelt then return pages.pelt end
  return items["pelt"], items.pelte, unknown.pelt, items[name]
end
return npc`

func TestSymbolReferencesMatchTheSetAndTheName(t *testing.T) {
	view, _ := analyzeSource(t, exampleContext(t), labels)
	references, err := view.SymbolReferences(scriptURI, "items", "pelt")
	require.NoError(t, err)
	// The same label read from quests, options and pages, from a table of
	// the document and from an unknown receiver is not a reference, and
	// neither is a string, a comment or a computed key.
	assert.Equal(t, []string{"4:28-32 pelt", "5:28-32 pelt", "9:16-20 pelt"}, locationTexts(t, view, references))

	for set, expected := range map[string][]string{
		"quests":  {"7:40-44 pelt"},
		"options": {"8:23-27 pelt"},
		"pages":   {"8:46-50 pelt"},
	} {
		references, err = view.SymbolReferences(scriptURI, set, "pelt")
		require.NoError(t, err)
		assert.Equal(t, expected, locationTexts(t, view, references), set)
	}

	// A label the context does not list is found by how it is written.
	references, err = view.SymbolReferences(scriptURI, "items", "pelte")
	require.NoError(t, err)
	assert.Equal(t, []string{"9:30-35 pelte"}, locationTexts(t, view, references))

	references, err = view.SymbolReferences(scriptURI, "items", "claw")
	require.NoError(t, err)
	encoded, err := json.Marshal(references)
	require.NoError(t, err)
	assert.Equal(t, "[]", string(encoded))

	_, err = view.SymbolReferences(scriptURI, "weapons", "pelt")
	require.ErrorIs(t, err, ErrUnknownSymbolSet)
	_, err = view.SymbolReferences(scriptURI, "mine", "pelt")
	require.ErrorIs(t, err, ErrUnknownSymbolSet)
	_, err = view.SymbolReferences(scriptURI, "items", "")
	require.ErrorIs(t, err, ErrInvalidQueryOptions)
}

func TestSymbolReferencesFollowTheDocumentContext(t *testing.T) {
	// A label that only one document's context declares is still the same
	// reference in a document whose context dropped it.
	emptied := contextWith(t, func(context *DocumentContext) { context.Symbols["items"] = nil })
	view, _ := analyzeSource(t, emptied, labels)
	references, err := view.SymbolReferences(scriptURI, "items", "pelt")
	require.NoError(t, err)
	assert.Equal(t, []string{"4:28-32 pelt", "5:28-32 pelt", "9:16-20 pelt"}, locationTexts(t, view, references))
}

func TestReferencesAndHighlightsOfASymbolAtTheCursor(t *testing.T) {
	const source = `return items.pelt, items["pelt"],items.pelt`
	view, _ := analyzeSource(t, exampleContext(t), source)
	expected, err := view.SymbolReferences(scriptURI, "items", "pelt")
	require.NoError(t, err)
	assert.Equal(t, []string{"0:13-17 pelt", "0:26-30 pelt", "0:39-43 pelt"}, locationTexts(t, view, expected))

	for _, offset := range []int{13, 15, 17, 26, 29, 30} {
		assertSymbolNavigation(t, view, offset, expected)
		// The client owns the declaration of a symbol.
		location, err := view.Definition(offset, scriptURI)
		require.NoError(t, err)
		assert.Nil(t, location)
	}

	for _, offset := range []int{24, 25, 31, 32} {
		assertSymbolNavigation(t, view, offset, []Location{})
	}
}

func TestReferencesAndHighlightsFollowQuotedSymbolAliasesAndUndeclaredLabels(t *testing.T) {
	const source = "local stock = items\r\nreturn \"𝄞\", stock['unknown'], items.unknown, quests['unknown']"
	view, _ := analyzeSource(t, exampleContext(t), source)
	for _, set := range []struct {
		name     string
		keys     []string
		expected []string
	}{
		{"items", []string{"stock['unknown", "items.unknown"}, []string{"1:20-27 unknown", "1:37-44 unknown"}},
		{"quests", []string{"quests['unknown"}, []string{"1:54-61 unknown"}},
	} {
		expected, err := view.SymbolReferences(scriptURI, set.name, "unknown")
		require.NoError(t, err)
		assert.Equal(t, set.expected, locationTexts(t, view, expected))
		for _, key := range set.keys {
			offset := strings.Index(source, key) + len(key) - len("unknown")
			assertSymbolNavigation(t, view, offset, expected)
			assertSymbolNavigation(t, view, offset+len("unknown"), expected)
		}
	}
}

func TestReferencesAndHighlightsIgnoreUnprovenQuotedKeys(t *testing.T) {
	for _, marked := range []string{
		`return items.pelt, "pe▮lt"`,
		`return items.pelt -- items["pe▮lt"]`,
		`local items = {pelt = 1}; return items["pe▮lt"]`,
		`return items.pelt, items["pe▮" .. "lt"]`,
		`return items.pelt, items["pe▮\x6ct"]`,
		`return items.pelt, items[ [[pe▮lt]] ]`,
	} {
		t.Run(marked, func(t *testing.T) {
			view, offset := analyzeSource(t, exampleContext(t), marked)
			assertSymbolNavigation(t, view, offset, []Location{})
		})
	}
}

func assertSymbolNavigation(t *testing.T, view *SemanticView, offset int, expected []Location) {
	t.Helper()
	references, err := view.References(offset, ReferenceOptions{URI: scriptURI})
	require.NoError(t, err)
	assert.Equal(t, expected, references, "offset %d", offset)

	highlights, err := view.DocumentHighlights(offset)
	require.NoError(t, err)
	require.Len(t, highlights, len(expected), "offset %d", offset)
	for index, highlight := range highlights {
		assert.Equal(t, HighlightRead, highlight.Kind)
		assert.Equal(t, expected[index].Range, highlight.Range)
	}
}

func TestNavigationRejectsOffsetsNoCursorCanBeAt(t *testing.T) {
	view, _ := analyzeSource(t, mustDefaultContext(t), "local clef = \"𝄞\"\nreturn clef")
	for _, offset := range []int{-1, 15, 1000} {
		_, err := view.Definition(offset, scriptURI)
		require.Error(t, err)
		_, err = view.References(offset, ReferenceOptions{})
		require.Error(t, err)
		_, err = view.DocumentHighlights(offset)
		require.Error(t, err)
		_, err = view.Rename(offset, RenameOptions{NewName: "other"})
		require.Error(t, err)
		assert.NotErrorIs(t, err, ErrRenameRejected)
	}
}

func TestNavigationOnIncompleteSource(t *testing.T) {
	marked := "local npc = {}\nlocal function helper(bag)\n  return bag\nend\nfunction npc.on_notice(ctx)\n  hel▮per(ctx.player.\n  if ) then\nreturn helper"
	view, offset := analyzeSource(t, exampleContext(t), marked)
	require.False(t, view.Syntax().Complete())
	location, err := view.Definition(offset, scriptURI)
	require.NoError(t, err)
	require.NotNil(t, location)
	assert.Equal(t, []string{"1:15-21 helper"}, locationTexts(t, view, []Location{*location}))
	references, err := view.References(offset, ReferenceOptions{URI: scriptURI})
	require.NoError(t, err)
	assert.Equal(t, []string{"5:2-8 helper", "7:7-13 helper"}, locationTexts(t, view, references))
}

const declaredGlobal = `local x = 1
local function f()
  global x
  return x
end
return x`

func TestNavigationStopsAtAnExplicitGlobalDeclaration(t *testing.T) {
	inner := strings.Replace(declaredGlobal, "return x\nend", "return ▮x\nend", 1)
	view, offset := analyzeSource(t, mustDefaultContext(t), inner)
	location, err := view.Definition(offset, scriptURI)
	require.NoError(t, err)
	assert.Nil(t, location, "the name read under the declaration is the global")
	references, err := view.References(offset, ReferenceOptions{URI: scriptURI, IncludeDeclaration: true})
	require.NoError(t, err)
	assert.Empty(t, references)
	highlights, err := view.DocumentHighlights(offset)
	require.NoError(t, err)
	assert.Empty(t, highlights)

	for name, marked := range map[string]string{
		"the declaration": strings.Replace(declaredGlobal, "local x", "local ▮x", 1),
		"the outer read":  strings.Replace(declaredGlobal, "end\nreturn x", "end\nreturn ▮x", 1),
	} {
		view, offset := analyzeSource(t, mustDefaultContext(t), marked)
		references, err := view.References(offset, ReferenceOptions{URI: scriptURI, IncludeDeclaration: true})
		require.NoError(t, err, name)
		assert.Equal(t, []string{"0:6-7 x", "5:7-8 x"}, locationTexts(t, view, references), name)
		highlights, err := view.DocumentHighlights(offset)
		require.NoError(t, err, name)
		ranges := make([]Range, len(highlights))
		for index, highlight := range highlights {
			ranges[index] = highlight.Range
		}
		assert.Equal(t, []string{"0:6-7 x", "5:7-8 x"}, rangeTexts(t, view, ranges...), name)
	}
}

func TestAGlobalDeclarationHidesALocalFromItsStatementToTheEndOfItsBlock(t *testing.T) {
	for name, example := range map[string]struct {
		source   string
		expected []string
	}{
		"a read before the declaration and one after its block": {
			source:   "local x = 1\ndo\n  print(x)\n  global x\n  x = 2\n  print(x)\nend\nreturn x",
			expected: []string{"0:6-7 x", "2:8-9 x", "7:7-8 x"},
		},
		"the initializer of the declaration": {
			source:   "local x = 1\ndo\n  global x = x\n  print(x)\nend",
			expected: []string{"0:6-7 x", "2:13-14 x"},
		},
		"a function nested under the declaration": {
			source:   "local x = 1\ndo\n  global x\n  local function f() return x end\nend\nreturn x",
			expected: []string{"0:6-7 x", "5:7-8 x"},
		},
		"the body of a global function of the same name": {
			source:   "local x = 1\ndo\n  global function x() return x end\n  x()\nend\nreturn x",
			expected: []string{"0:6-7 x", "5:7-8 x"},
		},
		"a wildcard declaration hides nothing": {
			source:   "local x = 1\ndo\n  global *\n  print(x)\nend",
			expected: []string{"0:6-7 x", "3:8-9 x"},
		},
		"another name is declared global": {
			source:   "local x = 1\ndo\n  global y\n  print(x)\nend",
			expected: []string{"0:6-7 x", "3:8-9 x"},
		},
	} {
		view, _ := analyzeSource(t, mustDefaultContext(t), example.source)
		references, err := view.References(strings.Index(example.source, "x"), ReferenceOptions{URI: scriptURI, IncludeDeclaration: true})
		require.NoError(t, err, name)
		assert.Equal(t, example.expected, locationTexts(t, view, references), name)
	}

	// A local declared after the global declaration takes the name back.
	source := "local x = 1\ndo\n  global x\n  local x = 2\n  print(▮x)\nend"
	view, offset := analyzeSource(t, mustDefaultContext(t), source)
	location, err := view.Definition(offset, scriptURI)
	require.NoError(t, err)
	require.NotNil(t, location)
	assert.Equal(t, []string{"3:8-9 x"}, locationTexts(t, view, []Location{*location}))
}

func TestADeclaredGlobalIsNotAttributedToTheLocalItHides(t *testing.T) {
	source := "local x <const> = function() end\nlocal function f()\n  global x\n  return ▮x\nend\nreturn x"
	view, offset := analyzeSource(t, mustDefaultContext(t), source)
	name, found := view.identifierAt(offset)
	require.True(t, found)
	reference, ok := view.ReferenceOf(name)
	require.True(t, ok)
	assert.Equal(t, ReferenceScriptGlobal, reference.Kind)
	assert.Nil(t, reference.Binding)

	outer := view.Bindings()[0]
	assert.False(t, outer.Captured(), "the function reads the global, not the local")
	visible := map[string]*Binding{}
	for _, binding := range view.VisibleAt(offset) {
		visible[binding.Binding.Name()] = binding.Binding
	}
	assert.NotContains(t, visible, "x")
	assert.Contains(t, visible, "f")

	texts := classifiedTexts(view)
	assert.Equal(t, []string{"return keyword", "x variable", "end keyword", "return keyword", "x function readonly"}, texts[len(texts)-5:])

	// Before the declaration and after a later local the name is a local.
	for marked, expected := range map[string]bool{
		"local x = 1\ndo\n  ▮\n  global x\nend":                       true,
		"local x = 1\ndo\n  global x\n  ▮\nend":                       false,
		"local x = 1\ndo\n  global x\n  local x = 2\n  ▮\nend":        true,
		"local x = 1\ndo\n  global x\nend\n▮":                         true,
		"local x = 1\ndo\n  global x\n  do ▮ end\nend":                false,
		"local function f(x)\n  global x\n  ▮\nend":                   false,
		"local x = 1\ndo\n  global function x() ▮ end\nend":           false,
		"local x = 1\ndo\n  local x = 2\n  global x\n  ▮\nend":        false,
		"local x = 1\ndo\n  global y\n  ▮\nend":                       true,
		"local x = 1\ndo\n  global x = ▮x\nend":                       true,
		"local x = 1\nfor x = 1, 2 do\n  global x\n  ▮\nend":          false,
		"local x = 1\ndo\n  global *\n  ▮\nend":                       true,
		"local x = 1\ndo\n  local y = function() global x end ▮\nend": true,
	} {
		view, offset := analyzeSource(t, mustDefaultContext(t), marked)
		listed := false
		for _, binding := range view.VisibleAt(offset) {
			listed = listed || binding.Binding.Name() == "x"
		}
		assert.Equal(t, expected, listed, marked)
	}
}
