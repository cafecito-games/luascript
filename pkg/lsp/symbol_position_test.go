package lsp_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/analysis"
	"github.com/cafecito-games/luascript/pkg/lsp"
	"github.com/cafecito-games/luascript/pkg/lsp/lsptest"
)

func TestSymbolAtPositionTracksContextPerDocumentAndSession(t *testing.T) {
	server := newServer(t, exampleOptions(t))
	first := start(t, server)
	second := start(t, server)
	_, err := first.Initialize(snippetClient(exampleContextJSON(t)))
	require.NoError(t, err)
	_, err = second.Initialize(nil)
	require.NoError(t, err)

	marked := "local stock = items\r\nreturn \"𝄞\", stock['pe▮lt']"
	source, wolfPosition := cursor(t, wolfURI, marked)
	_, bearPosition := cursor(t, bearURI, marked)
	require.NoError(t, first.Open(wolfURI, 1, source))
	require.NoError(t, first.Open(bearURI, 1, source))
	require.NoError(t, second.Open(wolfURI, 1, source))
	require.NoError(t, first.SetContext(bearURI, withoutItems(t)))

	query := func(session *lsptest.Session, position map[string]any, declared bool) {
		t.Helper()
		result, err := session.Call(lsp.MethodSymbolAtPosition, position)
		require.NoError(t, err)
		var symbol *analysis.SymbolAtPositionResult
		require.NoError(t, json.Unmarshal(result, &symbol))
		assert.Equal(t, &analysis.SymbolAtPositionResult{
			Set: "items", Name: "pelt", Declared: declared,
			Range: analysis.Range{
				Start: analysis.Position{Line: 1, Character: 20},
				End:   analysis.Position{Line: 1, Character: 24},
			},
		}, symbol)
	}
	query(first, wolfPosition, true)
	query(first, bearPosition, false)
	query(second, wolfPosition, false)

	// Replace only the context of each document. Both text versions stay at 1.
	require.NoError(t, first.SetContext(wolfURI, withoutItems(t)))
	require.NoError(t, first.SetContext(bearURI, exampleContextJSON(t)))
	query(first, wolfPosition, false)
	query(first, bearPosition, true)
	query(second, wolfPosition, false)
}

func TestSymbolAtPositionUsesThePositionRequestContract(t *testing.T) {
	session := startExample(t)
	require.NoError(t, session.Open(wolfURI, 1, "return \"𝄞\"\nreturn items.pelt"))

	for name, test := range map[string]struct {
		params any
		reason string
	}{
		"no params":          {nil, "params are required"},
		"missing a position": {document(wolfURI), "params need textDocument.uri, position.line and position.character"},
		"missing a URI": {map[string]any{
			"position": analysis.Position{},
		}, "params need textDocument.uri, position.line and position.character"},
		"wrong type": {with(document(wolfURI), map[string]any{
			"position": map[string]any{"line": 0, "character": "0"},
		}), "invalid params"},
		"closed document":  {lsptest.Position(bearURI, 0, 0), "is not open"},
		"out of bounds":    {lsptest.Position(wolfURI, 2, 0), "invalid position"},
		"negative":         {lsptest.Position(wolfURI, 0, -1), "invalid position"},
		"inside surrogate": {lsptest.Position(wolfURI, 0, 9), "invalid position"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := session.Call(lsp.MethodSymbolAtPosition, test.params)
			failure := responseError(t, err)
			assert.Equal(t, int(lsp.CodeInvalidParams), failure.Code)
			assert.Contains(t, failure.Message, test.reason)
		})
	}
	result, err := session.Call(lsp.MethodSymbolAtPosition, lsptest.Position(wolfURI, 1, 99))
	require.NoError(t, err)
	assert.Contains(t, string(result), `"name":"pelt"`, "past the line end clamps to the end of the name")
}
