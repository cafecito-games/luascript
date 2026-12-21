package lsp_test

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/analysis"
	"github.com/cafecito-games/luascript/pkg/lsp"
	"github.com/cafecito-games/luascript/pkg/lsp/lsptest"
)

func document(uri string) map[string]any {
	return map[string]any{"textDocument": map[string]any{"uri": uri}}
}

// with adds members to the params of a position request.
func with(position map[string]any, members map[string]any) map[string]any {
	params := map[string]any{}
	maps.Copy(params, position)
	maps.Copy(params, members)
	return params
}

func includeDeclaration(include bool) map[string]any {
	return map[string]any{"context": map[string]any{"includeDeclaration": include}}
}

func symbolReferences(uri, set, name string) map[string]any {
	return map[string]any{"uri": uri, "set": set, "name": name}
}

// The server must answer with exactly the bytes a Go host gets by encoding
// the value pkg/analysis returns for the same inputs.
func TestNavigationEncodesTheValuesOfTheAnalysis(t *testing.T) {
	cases := []struct {
		name   string
		marked string
	}{
		{"a local helper", "local npc = {}\nlocal function helper(bag)\n  return bag:take(items.pelt, 1)\nend\n" +
			"function npc.on_option_chosen(ctx, option)\n  hel▮per(ctx.player.bag)\n  return pages.thanks\nend\nreturn npc"},
		{"a symbol", optionHook("ctx.player.bag:take(items.pe▮lt, 1)\nreturn items.pelt, pages.thanks")},
		{"a host member", optionHook("return ctx.pla▮yer")},
		{"after non-BMP characters over CRLF", "local npc = {}\r\nlocal clef = \"𝄞 é\" local count = 1 -- 𝄞\r\nreturn clef, co▮unt, [[𝄞\r\n𝄞]], count"},
		{"incomplete source", "local npc = {}\nlocal function helper(bag) return bag end\nfunction npc.on_notice(ctx)\n  hel▮per(ctx.player.\nreturn npc"},
	}
	session := startExample(t)
	for index, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			source, position := cursor(t, wolfURI, testCase.marked)
			offset := byteOffset(testCase.marked)
			view := diagnose(t, exampleContextJSON(t), source).View
			if index == 0 {
				require.NoError(t, session.Open(wolfURI, 1, source))
			} else {
				require.NoError(t, session.Change(wolfURI, index+1, source))
			}

			result, err := session.Call("textDocument/semanticTokens/full", document(wolfURI))
			require.NoError(t, err)
			assert.Equal(t, encode(t, view.SemanticTokens()), string(result))

			result, err = session.Call("textDocument/documentSymbol", document(wolfURI))
			require.NoError(t, err)
			assert.Equal(t, encode(t, view.DocumentSymbols()), string(result))

			definition, err := view.Definition(offset, wolfURI)
			require.NoError(t, err)
			result, err = session.Call("textDocument/definition", position)
			require.NoError(t, err)
			assert.Equal(t, encode(t, definition), string(result))

			for _, include := range []bool{false, true} {
				references, err := view.References(offset, analysis.ReferenceOptions{URI: wolfURI, IncludeDeclaration: include})
				require.NoError(t, err)
				result, err = session.Call("textDocument/references", with(position, includeDeclaration(include)))
				require.NoError(t, err)
				assert.Equal(t, encode(t, references), string(result))
			}

			highlights, err := view.DocumentHighlights(offset)
			require.NoError(t, err)
			result, err = session.Call("textDocument/documentHighlight", position)
			require.NoError(t, err)
			assert.Equal(t, encode(t, highlights), string(result))

			symbols, err := view.SymbolReferences(wolfURI, "items", "pelt")
			require.NoError(t, err)
			result, err = session.Call(lsp.MethodSymbolReferences, symbolReferences(wolfURI, "items", "pelt"))
			require.NoError(t, err)
			assert.Equal(t, encode(t, symbols), string(result))

			prepared, err := view.PrepareRename(offset)
			require.NoError(t, err)
			result, err = session.Call("textDocument/prepareRename", position)
			require.NoError(t, err)
			assert.Equal(t, encode(t, prepared), string(result))

			edit, renameError := view.Rename(offset, analysis.RenameOptions{URI: wolfURI, NewName: "renamed"})
			result, err = session.Call("textDocument/rename", with(position, map[string]any{"newName": "renamed"}))
			if renameError != nil {
				failure := responseError(t, err)
				assert.Equal(t, int(lsp.CodeRequestFailed), failure.Code)
				assert.Equal(t, renameError.Error(), failure.Message)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, encode(t, edit), string(result))
		})
	}
}

func TestSemanticTokensUseThePublishedLegend(t *testing.T) {
	session := start(t, newServer(t, exampleOptions(t)))
	initialized, err := session.Initialize(snippetClient(exampleContextJSON(t)))
	require.NoError(t, err)
	var decoded struct {
		Capabilities struct {
			SemanticTokensProvider struct {
				Legend analysis.SemanticTokensLegend `json:"legend"`
				Full   bool                          `json:"full"`
			} `json:"semanticTokensProvider"`
		} `json:"capabilities"`
	}
	require.NoError(t, json.Unmarshal(initialized, &decoded))
	legend := decoded.Capabilities.SemanticTokensProvider.Legend
	assert.Equal(t, analysis.SemanticTokenLegend(), legend)
	assert.True(t, decoded.Capabilities.SemanticTokensProvider.Full)

	// "𝄞" is two UTF-16 code units, so the name after it starts at 23.
	require.NoError(t, session.Open(wolfURI, 1, "local clef = \"𝄞\" local set = items\nreturn set.pelt, set.pelte"))
	result, err := session.Call("textDocument/semanticTokens/full", document(wolfURI))
	require.NoError(t, err)
	var tokens analysis.SemanticTokens
	require.NoError(t, json.Unmarshal(result, &tokens))
	type token struct {
		line, character, length int
		tokenType               analysis.SemanticTokenType
	}
	var found []token
	line, character := 0, 0
	for index := 0; index < len(tokens.Data); index += 5 {
		if tokens.Data[index] > 0 {
			character = 0
		}
		line += int(tokens.Data[index])
		character += int(tokens.Data[index+1])
		found = append(found, token{line, character, int(tokens.Data[index+2]), legend.TokenTypes[tokens.Data[index+3]]})
	}
	assert.Equal(t, []token{
		{0, 0, 5, "keyword"}, {0, 6, 4, "variable"}, {0, 11, 1, "operator"}, {0, 13, 4, "string"},
		{0, 18, 5, "keyword"}, {0, 24, 3, "variable"}, {0, 28, 1, "operator"}, {0, 30, 5, "symbolSet"},
		{1, 0, 6, "keyword"}, {1, 7, 3, "variable"}, {1, 11, 4, "symbol"}, {1, 17, 3, "variable"}, {1, 21, 5, "unknownSymbol"},
	}, found)
}

func TestDocumentSymbolsAreFlatForAClientWithoutHierarchy(t *testing.T) {
	source := "local npc = {}\nlocal function helper(bag)\n  local function inner() end\nend\nfunction npc.on_notice(ctx) end\nreturn npc"
	session := start(t, newServer(t, exampleOptions(t)))
	_, err := session.Initialize(map[string]any{"capabilities": map[string]any{}})
	require.NoError(t, err)
	require.NoError(t, session.Open(wolfURI, 1, source))
	result, err := session.Call("textDocument/documentSymbol", document(wolfURI))
	require.NoError(t, err)
	assert.JSONEq(t, `[
		{"name":"helper","kind":12,"location":{"uri":"uzirworld-script:/wolf-hunt","range":{"start":{"line":1,"character":0},"end":{"line":3,"character":3}}}},
		{"name":"inner","kind":12,"containerName":"helper","location":{"uri":"uzirworld-script:/wolf-hunt","range":{"start":{"line":2,"character":2},"end":{"line":2,"character":28}}}},
		{"name":"npc.on_notice","kind":12,"location":{"uri":"uzirworld-script:/wolf-hunt","range":{"start":{"line":4,"character":0},"end":{"line":4,"character":31}}}}
	]`, string(result))

	require.NoError(t, session.Change(wolfURI, 2, "return 1"))
	result, err = session.Call("textDocument/documentSymbol", document(wolfURI))
	require.NoError(t, err)
	assert.Equal(t, "[]", string(result))

	// A client that reads nested symbols gets the outline of the analysis.
	nested := startExample(t)
	require.NoError(t, nested.Open(wolfURI, 1, source))
	result, err = nested.Call("textDocument/documentSymbol", document(wolfURI))
	require.NoError(t, err)
	assert.Contains(t, string(result), `"children":[{"name":"inner"`)
	assert.Contains(t, string(result), `"detail":"entry on_notice (ctx)"`)
}

// versionedClient announces that it applies versioned document changes.
func versionedClient(t testing.TB) map[string]any {
	params := snippetClient(exampleContextJSON(t))
	params["capabilities"].(map[string]any)["workspace"] = map[string]any{"workspaceEdit": map[string]any{"documentChanges": true}}
	return params
}

func TestRenameEditsNameTheVersionTheyWereComputedFrom(t *testing.T) {
	first, position := cursor(t, wolfURI, "local count = 1\nreturn cou▮nt")
	rename := with(position, map[string]any{"newName": "total"})

	plain := startExample(t)
	require.NoError(t, plain.Open(wolfURI, 4, first))
	result, err := plain.Call("textDocument/rename", rename)
	require.NoError(t, err)
	assert.JSONEq(t, `{"changes":{"uzirworld-script:/wolf-hunt":[
		{"range":{"start":{"line":0,"character":6},"end":{"line":0,"character":11}},"newText":"total"},
		{"range":{"start":{"line":1,"character":7},"end":{"line":1,"character":12}},"newText":"total"}
	]}}`, string(result))

	session := start(t, newServer(t, exampleOptions(t)))
	_, err = session.Initialize(versionedClient(t))
	require.NoError(t, err)
	require.NoError(t, session.Open(wolfURI, 4, first))
	pending, err := session.Request("textDocument/rename", rename)
	require.NoError(t, err)
	// The edit follows the request on the wire, so the rename is computed
	// from version 4 and says so, which lets the client refuse to apply it
	// to version 5.
	require.NoError(t, session.Change(wolfURI, 5, "local other = 1\nlocal count = 2\nreturn count"))
	result, err = pending.Await()
	require.NoError(t, err)
	assert.JSONEq(t, `{"documentChanges":[{"textDocument":{"uri":"uzirworld-script:/wolf-hunt","version":4},"edits":[
		{"range":{"start":{"line":0,"character":6},"end":{"line":0,"character":11}},"newText":"total"},
		{"range":{"start":{"line":1,"character":7},"end":{"line":1,"character":12}},"newText":"total"}
	]}]}`, string(result))

	result, err = session.Call("textDocument/rename", with(lsptest.Position(wolfURI, 2, 8), map[string]any{"newName": "total"}))
	require.NoError(t, err)
	assert.Contains(t, string(result), `"version":5`)
	assert.Contains(t, string(result), `{"line":1,"character":6}`)

	// Renaming to the current name changes nothing.
	result, err = session.Call("textDocument/rename", with(lsptest.Position(wolfURI, 2, 8), map[string]any{"newName": "count"}))
	require.NoError(t, err)
	assert.Equal(t, "null", string(result))
}

func TestRenameRejectionsFailTheRequestAndChangeNothing(t *testing.T) {
	session := startExample(t)
	source := optionHook("local bag = ctx.player.bag\nlocal count = 1\nbag:take(items.pelt, count) -- count\nreturn pages.thanks")
	require.NoError(t, session.Open(wolfURI, 1, source))
	at := func(text string) map[string]any {
		t.Helper()
		_, position := cursor(t, wolfURI, strings.Replace(source, text, "▮"+text, 1))
		return position
	}
	before, err := session.Call("textDocument/semanticTokens/full", document(wolfURI))
	require.NoError(t, err)

	for name, testCase := range map[string]struct {
		position map[string]any
		newName  string
		reason   string
	}{
		"a host global":    {at("items.pelt"), "stock", "only locals and upvalues can be renamed"},
		"a symbol":         {at("pelt, count"), "hide", "only locals and upvalues can be renamed"},
		"a host member":    {at("take("), "grab", "only locals and upvalues can be renamed"},
		"an entry name":    {at("on_option_chosen"), "on_other", "only locals and upvalues can be renamed"},
		"a keyword":        {at("return pages"), "x", "there is no name at the cursor"},
		"a comment":        {at("count\nreturn"), "x", "there is no name at the cursor"},
		"a reserved word":  {at("count = 1"), "while", `"while" is a reserved word`},
		"an invalid name":  {at("count = 1"), "two words", `"two words" is not a valid name`},
		"an empty name":    {at("count = 1"), "", `"" is not a valid name`},
		"capture":          {at("count = 1"), "bag", "would change what the name at line 5, column 1 refers to"},
		"capturing a host": {at("count = 1"), "items", "would change what the name at line 5, column 10 refers to"},
	} {
		_, err := session.Call("textDocument/rename", with(testCase.position, map[string]any{"newName": testCase.newName}))
		failure := responseError(t, err)
		assert.Equal(t, int(lsp.CodeRequestFailed), failure.Code, name)
		assert.Contains(t, failure.Message, testCase.reason, name)
	}

	// A rejected rename leaves the document answering as before.
	after, err := session.Call("textDocument/semanticTokens/full", document(wolfURI))
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after))
	result, err := session.Call("textDocument/rename", with(at("count = 1"), map[string]any{"newName": "amount"}))
	require.NoError(t, err)
	assert.Equal(t, 2, strings.Count(string(result), `"newText":"amount"`))

	// The reason quotes the client's own text, bounded.
	_, err = session.Call("textDocument/rename", with(at("count = 1"), map[string]any{"newName": strings.Repeat("x ", 4096)}))
	failure := responseError(t, err)
	assert.Equal(t, int(lsp.CodeRequestFailed), failure.Code)
	assert.LessOrEqual(t, len(failure.Message), lsp.MaxShowMessageBytes)
}

const labeled = `local npc = {}
local mine = { pelt = 1 }
function npc.on_option_chosen(ctx, option)
  local stock = items
  ctx.player.bag:take(items.pelt, mine.pelt)
  ctx.player.bag:take(stock.pelt, 1) -- items.pelt
  local quest = ctx.player:quest(quests.pelt)
  if option == options.pelt then return pages.pelt end
  return items["pelt"], "items.pelt", unknown.pelt
end
return npc`

func locationLines(t testing.TB, uri string, result json.RawMessage) []int {
	t.Helper()
	var locations []analysis.Location
	require.NoError(t, json.Unmarshal(result, &locations))
	require.NotNil(t, locations, "the result is an array")
	lines := []int{}
	for _, location := range locations {
		assert.Equal(t, uri, location.URI)
		lines = append(lines, location.Range.Start.Line)
	}
	return lines
}

func TestSymbolReferencesMatchTheURITheSetAndTheName(t *testing.T) {
	session := startExample(t)
	require.NoError(t, session.Open(wolfURI, 1, labeled))
	require.NoError(t, session.Open(bearURI, 1, optionHook("return items.pelt, quests.pelt")))

	result, err := session.Call(lsp.MethodSymbolReferences, symbolReferences(wolfURI, "items", "pelt"))
	require.NoError(t, err)
	// Sorted by position, and never the same label from another set, from a
	// table of the document, from a string or from a comment.
	assert.Equal(t, []int{4, 5, 8}, locationLines(t, wolfURI, result))
	assert.JSONEq(t, `{"uri":"uzirworld-script:/wolf-hunt","range":{"start":{"line":8,"character":16},"end":{"line":8,"character":20}}}`,
		string(lastElement(t, result)))

	for set, lines := range map[string][]int{"quests": {6}, "options": {7}, "pages": {7}} {
		result, err = session.Call(lsp.MethodSymbolReferences, symbolReferences(wolfURI, set, "pelt"))
		require.NoError(t, err)
		assert.Equal(t, lines, locationLines(t, wolfURI, result), set)
	}

	// Only the document the request names is searched.
	result, err = session.Call(lsp.MethodSymbolReferences, symbolReferences(bearURI, "items", "pelt"))
	require.NoError(t, err)
	assert.Equal(t, []int{2}, locationLines(t, bearURI, result))

	result, err = session.Call(lsp.MethodSymbolReferences, symbolReferences(wolfURI, "items", "claw"))
	require.NoError(t, err)
	assert.Equal(t, "[]", string(result))

	// The references are identified by how they are written, so they stay
	// the same when one document's context stops declaring the label.
	require.NoError(t, session.SetContext(wolfURI, withoutItems(t)))
	result, err = session.Call(lsp.MethodSymbolReferences, symbolReferences(wolfURI, "items", "pelt"))
	require.NoError(t, err)
	assert.Equal(t, []int{4, 5, 8}, locationLines(t, wolfURI, result))

	// Asking twice gives the same bytes.
	again, err := session.Call(lsp.MethodSymbolReferences, symbolReferences(wolfURI, "items", "pelt"))
	require.NoError(t, err)
	assert.Equal(t, string(result), string(again))
}

func lastElement(t testing.TB, array json.RawMessage) json.RawMessage {
	t.Helper()
	var elements []json.RawMessage
	require.NoError(t, json.Unmarshal(array, &elements))
	require.NotEmpty(t, elements)
	return elements[len(elements)-1]
}

func TestSymbolReferencesRejectWhatTheyCannotAnswer(t *testing.T) {
	session := startExample(t)
	require.NoError(t, session.Open(wolfURI, 1, labeled))
	for name, testCase := range map[string]struct {
		params any
		reason string
	}{
		"a document that is not open": {symbolReferences(bearURI, "items", "pelt"), "is not open"},
		"an unknown set":              {symbolReferences(wolfURI, "weapons", "pelt"), `unknown symbol set: "weapons"`},
		"a table of the document":     {symbolReferences(wolfURI, "mine", "pelt"), `unknown symbol set: "mine"`},
		"an empty name":               {symbolReferences(wolfURI, "items", ""), "the symbol name is empty"},
		"no set":                      {map[string]any{"uri": wolfURI, "name": "pelt"}, "params need uri, set and name"},
		"no name":                     {map[string]any{"uri": wolfURI, "set": "items"}, "params need uri, set and name"},
		"no uri":                      {map[string]any{"set": "items", "name": "pelt"}, "params need uri, set and name"},
		"a text document identifier":  {map[string]any{"textDocument": map[string]any{"uri": wolfURI}, "set": "items", "name": "pelt"}, "params need uri, set and name"},
		"a set that is a number":      {map[string]any{"uri": wolfURI, "set": 1, "name": "pelt"}, "invalid params"},
		"params that are an array":    {[]any{wolfURI, "items", "pelt"}, "params must be an object"},
		"no params":                   {nil, "params are required"},
	} {
		_, err := session.Call(lsp.MethodSymbolReferences, testCase.params)
		failure := responseError(t, err)
		assert.Equal(t, int(lsp.CodeInvalidParams), failure.Code, name)
		assert.Contains(t, failure.Message, testCase.reason, name)
	}

	_, err := session.Call(lsp.MethodSymbolReferences, symbolReferences(wolfURI, strings.Repeat("s", 8192), "pelt"))
	assert.LessOrEqual(t, len(responseError(t, err).Message), lsp.MaxShowMessageBytes)
}

func TestNavigationRejectsParamsItCannotUse(t *testing.T) {
	session := startExample(t)
	require.NoError(t, session.Open(wolfURI, 1, "local clef = \"𝄞\"\nreturn clef"))
	position := lsptest.Position(wolfURI, 1, 8)

	for name, testCase := range map[string]struct {
		method string
		params any
	}{
		"tokens of a closed document":           {"textDocument/semanticTokens/full", document(bearURI)},
		"tokens without a document":             {"textDocument/semanticTokens/full", map[string]any{}},
		"tokens with array params":              {"textDocument/semanticTokens/full", []any{wolfURI}},
		"symbols of a closed document":          {"textDocument/documentSymbol", document(bearURI)},
		"symbols without a document":            {"textDocument/documentSymbol", map[string]any{"textDocument": map[string]any{}}},
		"a definition without a position":       {"textDocument/definition", document(wolfURI)},
		"a definition inside a surrogate pair":  {"textDocument/definition", lsptest.Position(wolfURI, 0, 15)},
		"a highlight past the last line":        {"textDocument/documentHighlight", lsptest.Position(wolfURI, 2, 0)},
		"references without a context":          {"textDocument/references", position},
		"references with an empty context":      {"textDocument/references", with(position, map[string]any{"context": map[string]any{}})},
		"references with a text flag":           {"textDocument/references", with(position, map[string]any{"context": map[string]any{"includeDeclaration": "yes"}})},
		"references of a closed document":       {"textDocument/references", with(lsptest.Position(bearURI, 0, 0), includeDeclaration(true))},
		"references without a position":         {"textDocument/references", with(document(wolfURI), includeDeclaration(true))},
		"a rename without a new name":           {"textDocument/rename", position},
		"a rename with a null name":             {"textDocument/rename", with(position, map[string]any{"newName": nil})},
		"a rename with a numeric name":          {"textDocument/rename", with(position, map[string]any{"newName": 3})},
		"a rename inside a surrogate pair":      {"textDocument/rename", with(lsptest.Position(wolfURI, 0, 15), map[string]any{"newName": "x"})},
		"a rename of a closed document":         {"textDocument/rename", with(lsptest.Position(bearURI, 0, 0), map[string]any{"newName": "x"})},
		"a rename without params":               {"textDocument/rename", nil},
		"a highlight with a fractional column":  {"textDocument/documentHighlight", map[string]any{"textDocument": map[string]any{"uri": wolfURI}, "position": map[string]any{"line": 0, "character": 1.5}}},
		"a definition with a negative position": {"textDocument/definition", lsptest.Position(wolfURI, -1, 0)},
	} {
		_, err := session.Call(testCase.method, testCase.params)
		assert.Equal(t, int(lsp.CodeInvalidParams), responseError(t, err).Code, name)
	}

	// The document still answers.
	result, err := session.Call("textDocument/definition", position)
	require.NoError(t, err)
	assert.Contains(t, string(result), `"start":{"line":0,"character":6}`)
}

// Text over the active limit is never analyzed, so there is nothing to
// color, outline or follow, and nothing stale is served in its place.
func TestNavigationOfTextOverTheLimitIsNull(t *testing.T) {
	options := exampleOptions(t)
	options.Limits.MaxSourceBytes = 64
	session := start(t, newServer(t, options))
	_, err := session.Initialize(snippetClient(exampleContextJSON(t)))
	require.NoError(t, err)
	require.NoError(t, session.Open(wolfURI, 1, "local count = 1\nreturn count"))
	result, err := session.Call("textDocument/definition", lsptest.Position(wolfURI, 1, 8))
	require.NoError(t, err)
	require.NotEqual(t, "null", string(result))

	require.NoError(t, session.Change(wolfURI, 2, "local count = 1\nreturn count -- "+strings.Repeat("padding ", 16)))
	position := lsptest.Position(wolfURI, 1, 8)
	for method, params := range map[string]any{
		"textDocument/semanticTokens/full": document(wolfURI),
		"textDocument/documentSymbol":      document(wolfURI),
		"textDocument/definition":          position,
		"textDocument/references":          with(position, includeDeclaration(true)),
		"textDocument/documentHighlight":   position,
		"textDocument/prepareRename":       position,
		"textDocument/rename":              with(position, map[string]any{"newName": "total"}),
		lsp.MethodSymbolReferences:         symbolReferences(wolfURI, "items", "pelt"),
		lsp.MethodSymbolAtPosition:         position,
	} {
		result, err := session.Call(method, params)
		require.NoError(t, err, method)
		assert.Equal(t, "null", string(result), method)
	}
}

// Two documents with the same text and different contexts are answered
// independently, and repeated requests return the same bytes.
func TestNavigationIsIsolatedPerDocumentAndRepeatable(t *testing.T) {
	session := startExample(t)
	source := optionHook("return items.pelt")
	require.NoError(t, session.Open(wolfURI, 1, source))
	require.NoError(t, session.Open(bearURI, 1, source))
	require.NoError(t, session.SetContext(bearURI, withoutItems(t)))

	wolf, err := session.Call("textDocument/semanticTokens/full", document(wolfURI))
	require.NoError(t, err)
	bear, err := session.Call("textDocument/semanticTokens/full", document(bearURI))
	require.NoError(t, err)
	assert.Equal(t, encode(t, diagnose(t, exampleContextJSON(t), source).View.SemanticTokens()), string(wolf))
	assert.Equal(t, encode(t, diagnose(t, withoutItems(t), source).View.SemanticTokens()), string(bear))
	assert.NotEqual(t, string(wolf), string(bear), "pelt is a symbol in one document and an unknown symbol in the other")

	for range 3 {
		again, err := session.Call("textDocument/semanticTokens/full", document(wolfURI))
		require.NoError(t, err)
		assert.Equal(t, string(wolf), string(again))
	}
}
