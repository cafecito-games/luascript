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
		"a table field":    "local npc = { size = 1 }\nreturn npc.si▮ze",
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
	marked := strings.Replace(labels, "take(items.pelt", "take(items.pe▮lt", 1)
	view, offset := analyzeSource(t, exampleContext(t), marked)
	references, err := view.References(offset, ReferenceOptions{URI: scriptURI})
	require.NoError(t, err)
	expected, err := view.SymbolReferences(scriptURI, "items", "pelt")
	require.NoError(t, err)
	assert.Equal(t, expected, references)

	highlights, err := view.DocumentHighlights(offset)
	require.NoError(t, err)
	require.Len(t, highlights, 3)
	for index, highlight := range highlights {
		assert.Equal(t, HighlightRead, highlight.Kind)
		assert.Equal(t, expected[index].Range, highlight.Range)
	}

	// The client owns the declaration of a symbol.
	location, err := view.Definition(offset, scriptURI)
	require.NoError(t, err)
	assert.Nil(t, location)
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
