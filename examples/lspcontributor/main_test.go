package main

import (
	"encoding/json"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/lsp/lsptest"
)

const (
	documentURI     = "questscript:/greeting"
	documentContext = `{"schema_version": 1, "symbols": {"quests": [{"name": "hunt"}]}}`
	source          = "local npc = {}\n" +
		"function npc.on_greet(player)\n" +
		"  player:start(\"hunt\") -- see \n" +
		"end\n" +
		"return npc"
)

// The example must build from what a host outside this module can import:
// the standard library and the public packages.
func TestTheExampleImportsOnlyPublicPackages(t *testing.T) {
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	const module = "github.com/cafecito-games/luascript/"
	imported := 0
	for _, name := range files {
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		require.NoError(t, err)
		for _, spec := range file.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			require.NoError(t, err)
			if !strings.HasPrefix(path, module) {
				continue
			}
			imported++
			assert.True(t, strings.HasPrefix(path, module+"pkg/"), "%s imports %s", name, path)
		}
	}
	assert.Positive(t, imported)
}

func TestTheContributorAddsToAllFourResults(t *testing.T) {
	server, err := newServer()
	require.NoError(t, err)
	session := lsptest.Start(server)
	t.Cleanup(func() { _ = session.Abort() })
	result, err := session.Initialize(map[string]any{
		"capabilities": map[string]any{"textDocument": map[string]any{
			"hover": map[string]any{"contentFormat": []string{"markdown"}},
		}},
		"initializationOptions": map[string]any{"defaultContext": json.RawMessage(documentContext)},
	})
	require.NoError(t, err)
	assert.Contains(t, string(result), `"codeActionProvider":true`)
	require.NoError(t, session.Open(documentURI, 1, source))

	// The built-in analysis rejects a string where the method takes a quest,
	// and the contributor says what to write instead.
	literal := `{"start":{"line":2,"character":15},"end":{"line":2,"character":21}}`
	contributed := `{"range":` + literal + `,"severity":3,"code":"questbook.quest-literal","source":"questbook",` +
		`"message":"this string names the quest \"hunt\": use quests.hunt","data":{"quest":"hunt"}}`
	published, err := session.DiagnosticsAt(documentURI, 1)
	require.NoError(t, err)
	require.Len(t, published.Diagnostics, 2)
	assert.Contains(t, string(published.Diagnostics[0]), `"code":"argument-type"`)
	assert.Equal(t, contributed, string(published.Diagnostics[1]))

	actions, err := session.Call("textDocument/codeAction", map[string]any{
		"textDocument": map[string]any{"uri": documentURI},
		"range":        json.RawMessage(literal),
		"context":      map[string]any{"diagnostics": published.Diagnostics},
	})
	require.NoError(t, err)
	assert.Equal(t, `[{"title":"Use quests.hunt","kind":"quickfix","diagnostics":[`+contributed+`],"isPreferred":true,`+
		`"edit":{"changes":{"`+documentURI+`":[{"range":`+literal+`,"newText":"quests.hunt"}]}}}]`, string(actions))

	hover, err := session.Call("textDocument/hover", lsptest.Position(documentURI, 2, 3))
	require.NoError(t, err)
	var described struct {
		Contents struct{ Value string }
	}
	require.NoError(t, json.Unmarshal(hover, &described))
	builtin, added, extended := strings.Cut(described.Contents.Value, "\n\n---\n\n")
	require.True(t, extended, described.Contents.Value)
	assert.Contains(t, builtin, "player")
	assert.Equal(t, "Inferred value: Player", added)

	completion, err := session.Call("textDocument/completion", lsptest.Position(documentURI, 2, 30))
	require.NoError(t, err)
	assert.JSONEq(t, `{"isIncomplete": false, "items": [{
		"label": "on_greet", "kind": 3, "detail": "entry", "sortText": "00000", "insertTextFormat": 1,
		"textEdit": {"range": {"start": {"line": 2, "character": 30}, "end": {"line": 2, "character": 30}}, "newText": "on_greet"}
	}]}`, string(completion))

	require.NoError(t, session.End())
}

func TestTheHostAdvertisesItsQuickFixHelpCommand(t *testing.T) {
	server, err := newServer()
	require.NoError(t, err)
	session := lsptest.Start(server)
	t.Cleanup(func() { _ = session.Abort() })
	result, err := session.Initialize(json.RawMessage(`{
		"capabilities": {"textDocument": {"codeAction": {
			"codeActionLiteralSupport": {"codeActionKind": {"valueSet": ["quickfix"]}},
			"documentationSupport": true
		}}}
	}`))
	require.NoError(t, err)
	var initialized struct {
		Capabilities struct {
			CodeActionProvider struct {
				Documentation []struct {
					Kind    string
					Command struct {
						Title, Command string
						Arguments      []string
					}
				}
			}
		}
	}
	require.NoError(t, json.Unmarshal(result, &initialized))
	documentation := initialized.Capabilities.CodeActionProvider.Documentation
	require.Len(t, documentation, 1)
	assert.Equal(t, "quickfix", documentation[0].Kind)
	assert.Equal(t, "About LuaScript quick fixes", documentation[0].Command.Title)
	assert.Equal(t, "questscript.showHelp", documentation[0].Command.Command)
	assert.Equal(t, []string{quickFixHelp}, documentation[0].Command.Arguments)
	require.NoError(t, session.End())
}
