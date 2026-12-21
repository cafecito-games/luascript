package analysis

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// classifiedTexts renders each classified token as "text type", with the
// modifier names after it.
func classifiedTexts(view *SemanticView) []string {
	source := view.Syntax().Source()
	legend := SemanticTokenLegend()
	var rendered []string
	for _, token := range view.ClassifyTokens() {
		words := []string{source[token.Span.Start:token.Span.End], string(token.Type)}
		for bit, modifier := range legend.TokenModifiers {
			if token.Modifiers&(1<<bit) != 0 {
				words = append(words, modifier)
			}
		}
		rendered = append(rendered, strings.Join(words, " "))
	}
	return rendered
}

// decodedToken is one semantic token with absolute coordinates.
type decodedToken struct {
	Line, Character, Length int
	Type                    SemanticTokenType
	Modifiers               SemanticTokenModifiers
}

func decodeSemanticTokens(t testing.TB, tokens *SemanticTokens) []decodedToken {
	t.Helper()
	require.Zero(t, len(tokens.Data)%5)
	legend := SemanticTokenLegend()
	var decoded []decodedToken
	line, character := 0, 0
	for index := 0; index < len(tokens.Data); index += 5 {
		if tokens.Data[index] > 0 {
			character = 0
		}
		line += int(tokens.Data[index])
		character += int(tokens.Data[index+1])
		decoded = append(decoded, decodedToken{
			Line: line, Character: character, Length: int(tokens.Data[index+2]),
			Type: legend.TokenTypes[tokens.Data[index+3]], Modifiers: SemanticTokenModifiers(tokens.Data[index+4]),
		})
	}
	return decoded
}

func TestSemanticTokenLegendIsStable(t *testing.T) {
	// The legend is a wire format: clients and stored fixtures index into
	// it, so an entry may only ever be appended.
	encoded, err := json.Marshal(SemanticTokenLegend())
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"tokenTypes": ["comment", "keyword", "string", "number", "operator", "variable", "parameter",
			"function", "method", "property", "namespace",
			"entryFunction", "hostMember", "symbolSet", "symbol", "unknownSymbol"],
		"tokenModifiers": ["declaration", "readonly", "defaultLibrary"]
	}`, string(encoded))

	legend := SemanticTokenLegend()
	legend.TokenTypes[0], legend.TokenModifiers[0] = "changed", "changed"
	assert.Equal(t, SemanticTokenComment, SemanticTokenLegend().TokenTypes[0], "the legend is returned as a copy")
	assert.Equal(t, "declaration", SemanticTokenLegend().TokenModifiers[0])
}

func TestSemanticTokensClassifyStandardAndCustomTypes(t *testing.T) {
	source := strings.Join([]string{
		"-- header",
		"local npc = {}",
		"local limit <const> = 3",
		"local function helper(bag, ...)",
		"  return bag:take(items.pelt, limit)",
		"end",
		"function npc.on_option_chosen(ctx, option)",
		"  local note = \"hello\" .. ctx.params.pelts",
		"  if option == options.hand_over and not ctx.player.bag.missing then helper(ctx.player.bag) end",
		"  local size = math.floor(math.pi) + #note + note:len()",
		"  unknown_thing(items.pelte, coroutine.create, quests[\"hunt\"])",
		"  counter = { field = 1 }",
		"  for index in pairs(npc) do counter.field = index end",
		"  return pages.thanks",
		"end",
		"function npc:tick(delta) self.count = delta goto done ::done:: end",
		"npc.on_notice = function(ctx) end",
		"return npc",
	}, "\n")
	view, _ := analyzeSource(t, exampleContext(t), source)

	assert.Equal(t, []string{
		"-- header comment",
		"local keyword", "npc variable declaration", "= operator",
		"local keyword", "limit variable declaration readonly", "= operator", "3 number",
		"local keyword", "function keyword", "helper function declaration", "bag parameter declaration",
		"return keyword", "bag parameter", "take hostMember", "items symbolSet", "pelt symbol", "limit variable readonly",
		"end keyword",
		"function keyword", "npc variable", "on_option_chosen entryFunction declaration", "ctx parameter declaration", "option parameter declaration",
		"local keyword", "note variable declaration", "= operator", "\"hello\" string", ".. operator",
		"ctx parameter", "params hostMember", "pelts hostMember",
		"if keyword", "option parameter", "== operator", "options symbolSet", "hand_over symbol", "and keyword", "not keyword",
		"ctx parameter", "player hostMember", "bag hostMember", "missing property", "then keyword",
		"helper function", "ctx parameter", "player hostMember", "bag hostMember", "end keyword",
		"local keyword", "size variable declaration", "= operator",
		"math namespace defaultLibrary", "floor function defaultLibrary", "math namespace defaultLibrary", "pi property defaultLibrary",
		"+ operator", "# operator", "note variable", "+ operator", "note variable", "len method defaultLibrary",
		// An unknown global and an excluded builtin are not classified.
		"items symbolSet", "pelte unknownSymbol", "create property", "quests symbolSet", "\"hunt\" string",
		"counter variable", "= operator", "field property declaration", "= operator", "1 number",
		"for keyword", "index variable declaration", "in keyword", "pairs function defaultLibrary", "npc variable", "do keyword",
		"counter variable", "field property", "= operator", "index variable", "end keyword",
		"return keyword", "pages symbolSet", "thanks symbol",
		"end keyword",
		// A label is not classified.
		"function keyword", "npc variable", "tick method declaration", "delta parameter declaration",
		"self parameter", "count property", "= operator", "delta parameter", "goto keyword", "end keyword",
		"npc variable", "on_notice entryFunction declaration", "= operator", "function keyword", "ctx parameter declaration", "end keyword",
		"return keyword", "npc variable",
	}, classifiedTexts(view))

	used := make(map[SemanticTokenType]bool)
	for _, token := range view.ClassifyTokens() {
		used[token.Type] = true
	}
	for _, tokenType := range SemanticTokenLegend().TokenTypes {
		assert.True(t, used[tokenType], "the source exercises %s", tokenType)
	}
}

func TestSemanticTokensFollowWhatALocalHolds(t *testing.T) {
	source := "local run = function() end\nlocal alias = items\nrun(alias.pelt, alias.nothing)\nlocal other = {}\nother.pelt = 1\nglobal function shared() end\nfunction late() end"
	view, _ := analyzeSource(t, exampleContext(t), source)
	assert.Equal(t, []string{
		"local keyword", "run function declaration", "= operator", "function keyword", "end keyword",
		"local keyword", "alias variable declaration", "= operator", "items symbolSet",
		// A symbol is identified through an alias of its set.
		"run function", "alias variable", "pelt symbol", "alias variable", "nothing unknownSymbol",
		"local keyword", "other variable declaration", "= operator",
		// The same spelling on a table of the document is a plain field.
		"other variable", "pelt property", "= operator", "1 number",
		// Where "global" is not reserved it still reads as the keyword of
		// its statement.
		"global keyword", "function keyword", "shared function declaration", "end keyword",
		"function keyword", "late function declaration", "end keyword",
	}, classifiedTexts(view))
}

func TestSemanticTokensEncodeUTF16DeltasPerLine(t *testing.T) {
	// A non-BMP character is two UTF-16 code units and four bytes, "é" is
	// one unit and two bytes, and every terminator style ends a line.
	source := "local a = \"𝄞é\" local b = 1 -- 𝄞 tail\r\nlocal text = [[one\r\ntwo 𝄞]] local c = 2\r--[[ first\nsecond ]] local d = 3"
	view, _ := analyzeSource(t, mustDefaultContext(t), source)
	variable := func(line, character int) decodedToken {
		return decodedToken{Line: line, Character: character, Length: 1, Type: SemanticTokenVariable, Modifiers: SemanticModifierDeclaration}
	}
	plain := func(line, character, length int, tokenType SemanticTokenType) decodedToken {
		return decodedToken{Line: line, Character: character, Length: length, Type: tokenType}
	}
	assert.Equal(t, []decodedToken{
		plain(0, 0, 5, SemanticTokenKeyword), variable(0, 6), plain(0, 8, 1, SemanticTokenOperator),
		plain(0, 10, 5, SemanticTokenString),
		plain(0, 16, 5, SemanticTokenKeyword), variable(0, 22), plain(0, 24, 1, SemanticTokenOperator), plain(0, 26, 1, SemanticTokenNumber),
		plain(0, 28, 10, SemanticTokenComment),
		plain(1, 0, 5, SemanticTokenKeyword),
		{Line: 1, Character: 6, Length: 4, Type: SemanticTokenVariable, Modifiers: SemanticModifierDeclaration},
		plain(1, 11, 1, SemanticTokenOperator),
		// The long string is one token per line, without the terminator.
		plain(1, 13, 5, SemanticTokenString), plain(2, 0, 8, SemanticTokenString),
		plain(2, 9, 5, SemanticTokenKeyword), variable(2, 15), plain(2, 17, 1, SemanticTokenOperator), plain(2, 19, 1, SemanticTokenNumber),
		plain(3, 0, 10, SemanticTokenComment), plain(4, 0, 9, SemanticTokenComment),
		plain(4, 10, 5, SemanticTokenKeyword), variable(4, 16), plain(4, 18, 1, SemanticTokenOperator), plain(4, 20, 1, SemanticTokenNumber),
	}, decodeSemanticTokens(t, view.SemanticTokens()))

	// Every delta is relative to the token before it.
	data := view.SemanticTokens().Data
	assert.Equal(t, []uint32{0, 0, 5, 1, 0, 0, 6, 1, 5, 1, 0, 2, 1, 4, 0, 0, 2, 5, 2, 0}, data[:20])
}

func mustDefaultContext(t testing.TB) *ValidatedContext {
	t.Helper()
	context, err := mustDefaultProfile(t).ValidateContext(EmptyDocumentContext())
	require.NoError(t, err)
	return context
}

func TestSemanticTokensOfIncompleteSource(t *testing.T) {
	source := "local npc = {}\nlocal function helper(bag)\n  return bag:take(items.pelt, \nend\nfunction npc.on_notice(ctx)\n  ctx.player.\n  if ) ) then\nreturn npc -- unfinished [["
	view, _ := analyzeSource(t, exampleContext(t), source)
	require.False(t, view.Syntax().Complete())
	texts := classifiedTexts(view)
	for _, expected := range []string{
		"helper function declaration", "bag parameter", "take method", "items symbolSet", "pelt symbol",
		"on_notice entryFunction declaration", "ctx parameter", "player hostMember",
		"if keyword", "then keyword", "return keyword", "-- unfinished [[ comment",
	} {
		assert.Contains(t, texts, expected)
	}

	// Tokens never overlap and stay in source order, whatever was recovered.
	end := 0
	for _, token := range view.ClassifyTokens() {
		assert.GreaterOrEqual(t, token.Span.Start, end)
		assert.Greater(t, token.Span.End, token.Span.Start)
		end = token.Span.End
	}
}

func TestSemanticTokensOfEmptyAndUnanalyzedSource(t *testing.T) {
	view, _ := analyzeSource(t, exampleContext(t), "")
	encoded, err := json.Marshal(view.SemanticTokens())
	require.NoError(t, err)
	assert.JSONEq(t, `{"data":[]}`, string(encoded))

	// With the inference budget exhausted nothing is resolved, and a name
	// is still classified by how it is written.
	snapshot, err := ParseSyntax([]byte("local bag = ctx.player.bag\nbag:take(items.pelt)"), SyntaxOptions{})
	require.NoError(t, err)
	limited, err := Analyze(snapshot, exampleContext(t), SemanticOptions{MaxSteps: 1})
	require.NoError(t, err)
	require.False(t, limited.Complete())
	assert.Equal(t, []string{
		"local keyword", "bag variable declaration", "= operator", "player property", "bag property",
		"bag variable", "take method", "items symbolSet", "pelt property",
	}, classifiedTexts(limited))
}

func TestSemanticTokensAreDeterministic(t *testing.T) {
	source := optionHook("local bag = ctx.player.bag\nbag:take(items.pelt, 1)\nreturn pages.thanks")
	first, _ := analyzeSource(t, exampleContext(t), source)
	second, _ := analyzeSource(t, exampleContext(t), source)
	assert.Equal(t, first.SemanticTokens(), second.SemanticTokens())
	assert.Equal(t, first.ClassifyTokens(), second.ClassifyTokens())
}

func TestSemanticTokensDoNotDeclareAFunctionOnTheReceiverOfAnUnnamedMethod(t *testing.T) {
	source := "local npc = {}\nfunction npc:"
	view, _ := analyzeSource(t, exampleContext(t), source)
	assert.Equal(t, []string{
		"local keyword", "npc variable declaration", "= operator", "function keyword", "npc variable",
	}, classifiedTexts(view))

	// The receiver is read, not assigned, so the local keeps its table.
	highlights, err := view.DocumentHighlights(strings.LastIndex(source, "npc"))
	require.NoError(t, err)
	require.Len(t, highlights, 2)
	assert.Equal(t, HighlightRead, highlights[1].Kind)
	assert.False(t, view.Bindings()[0].Reassigned())
}
