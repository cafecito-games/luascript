package lsp_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/lsp"
	"github.com/cafecito-games/luascript/pkg/lsp/lsptest"
)

func TestPrepareRenameNegotiatesPerSession(t *testing.T) {
	server := newServer(t, exampleOptions(t))
	for _, testCase := range []struct {
		name       string
		rename     map[string]any
		advertised string
	}{
		{"supported", map[string]any{"prepareSupport": true}, `"renameProvider":{"prepareProvider":true}`},
		{"disabled", map[string]any{"prepareSupport": false}, `"renameProvider":true`},
		{"absent", nil, `"renameProvider":true`},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			session := start(t, server)
			params := snippetClient(exampleContextJSON(t))
			if testCase.rename != nil {
				params["capabilities"].(map[string]any)["textDocument"].(map[string]any)["rename"] = testCase.rename
			}
			result, err := session.Initialize(params)
			require.NoError(t, err)
			assert.Contains(t, string(result), testCase.advertised)

			source, position := cursor(t, wolfURI, "local count = 1\r\nreturn \"𝄞\", cou▮nt")
			require.NoError(t, session.Open(wolfURI, 1, source))
			if testCase.rename["prepareSupport"] == true {
				result, err := session.Call("textDocument/prepareRename", position)
				require.NoError(t, err)
				assert.JSONEq(t, `{"range":{"start":{"line":1,"character":13},"end":{"line":1,"character":18}},"placeholder":"count"}`, string(result))
			}

			result, err = session.Call("textDocument/rename", with(position, map[string]any{"newName": "total"}))
			require.NoError(t, err)
			assert.Contains(t, string(result), `"newText":"total"`)
		})
	}
}

func TestInitializeRejectsMalformedPrepareRenameSupport(t *testing.T) {
	session := start(t, newServer(t, exampleOptions(t)))
	params := snippetClient(exampleContextJSON(t))
	params["capabilities"].(map[string]any)["textDocument"].(map[string]any)["rename"] = map[string]any{"prepareSupport": "true"}
	_, err := session.Initialize(params)
	assert.Equal(t, int(lsp.CodeInvalidParams), responseError(t, err).Code)
	result, err := session.Initialize(snippetClient(exampleContextJSON(t)))
	require.NoError(t, err)
	assert.Contains(t, string(result), `"renameProvider":true`)
}

func TestRenameChecksTheCurrentSnapshotAfterPreparation(t *testing.T) {
	session := startExample(t)
	source, position := cursor(t, wolfURI, "local count = 1\nreturn cou▮nt")
	require.NoError(t, session.Open(wolfURI, 1, source))
	result, err := session.Call("textDocument/prepareRename", position)
	require.NoError(t, err)
	assert.Contains(t, string(result), `"placeholder":"count"`)

	// The snapshot now has a global reference that the proposed name would capture.
	require.NoError(t, session.Change(wolfURI, 2, source+", total"))
	_, err = session.Call("textDocument/rename", with(position, map[string]any{"newName": "total"}))
	failure := responseError(t, err)
	assert.Equal(t, int(lsp.CodeRequestFailed), failure.Code)
	assert.Contains(t, failure.Message, "would change what the name")

	// The same position is ineligible when the local declaration disappears.
	require.NoError(t, session.Change(wolfURI, 3, "-- no local\nreturn count"))
	result, err = session.Call("textDocument/prepareRename", position)
	require.NoError(t, err)
	assert.Equal(t, "null", string(result))
	_, err = session.Call("textDocument/rename", with(position, map[string]any{"newName": "total"}))
	assert.Equal(t, int(lsp.CodeRequestFailed), responseError(t, err).Code)
}

func TestPrepareRenameRejectsInvalidParams(t *testing.T) {
	session := startExample(t)
	require.NoError(t, session.Open(wolfURI, 1, "local clef = \"𝄞\""))
	for _, params := range []any{
		nil,
		document(wolfURI),
		with(document(wolfURI), map[string]any{"position": map[string]any{"line": 0, "character": "0"}}),
		lsptest.Position("script:/closed", 0, 0),
		lsptest.Position(wolfURI, 1, 0),
		lsptest.Position(wolfURI, 0, -1),
		lsptest.Position(wolfURI, 0, 15),
	} {
		_, err := session.Call("textDocument/prepareRename", params)
		assert.Equal(t, int(lsp.CodeInvalidParams), responseError(t, err).Code, "%v", params)
	}
}
