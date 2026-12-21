package lsp_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/analysis"
	"github.com/cafecito-games/luascript/pkg/lsp"
	"github.com/cafecito-games/luascript/pkg/lsp/lsptest"
)

// byteOffset is the offset of the ▮ marker in the source without it.
func byteOffset(marked string) int {
	return strings.Index(marked, "▮")
}

// The server must answer with exactly the bytes a Go host gets by encoding
// the value pkg/analysis returns for the same inputs and options.
func TestQueriesEncodeTheValuesOfTheAnalysis(t *testing.T) {
	markdown := analysis.MarkupMarkdown
	cases := []struct {
		name   string
		marked string
	}{
		{"member completion", optionHook("local hunt = ctx.player:quest(quests.hunt)\nhunt:▮")},
		{"argument completion", optionHook("local bag = ctx.player.bag\nbag:take(▮")},
		{"second argument", optionHook("local bag = ctx.player.bag\nbag:take(items.pelt, ▮")},
		{"entry snippets", "local npc = {}\nfunction npc.▮\nreturn npc"},
		{"hover", optionHook("ctx.player.bag:ta▮ke(items.pelt, 1)\nreturn pages.thanks")},
		{"nothing to say", optionHook("local count = 1 ▮\nreturn pages.thanks")},
		{"after a non-BMP character over CRLF", "local npc = {}\r\nlocal note = \"𝄞 é\" local same = npc.▮\r\nreturn npc"},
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

			list, err := view.Completion(offset, analysis.CompletionOptions{SnippetSupport: true, DocumentationFormat: markdown})
			require.NoError(t, err)
			result, err := session.Call("textDocument/completion", position)
			require.NoError(t, err)
			assert.Equal(t, encode(t, list), string(result))

			hover, err := view.Hover(offset, analysis.HoverOptions{ContentFormat: markdown})
			require.NoError(t, err)
			result, err = session.Call("textDocument/hover", position)
			require.NoError(t, err)
			assert.Equal(t, encode(t, hover), string(result))

			help, err := view.SignatureHelp(offset, analysis.SignatureHelpOptions{DocumentationFormat: markdown, LabelOffsetSupport: true})
			require.NoError(t, err)
			result, err = session.Call("textDocument/signatureHelp", position)
			require.NoError(t, err)
			assert.Equal(t, encode(t, help), string(result))
		})
	}
}

func TestQueriesFollowTheNegotiatedCapabilities(t *testing.T) {
	entries, entryPosition := cursor(t, wolfURI, "local npc = {}\nfunction npc.▮\nreturn npc")
	call, callPosition := cursor(t, bearURI, optionHook("ctx.player.bag:take(▮"))
	hovered, hoverPosition := cursor(t, "uzirworld-script:/hover", optionHook("ctx.player.bag:ta▮ke(items.pelt, 1)\nreturn pages.thanks"))

	ask := func(t *testing.T, params any) (completion, help, hover json.RawMessage) {
		session := start(t, newServer(t, exampleOptions(t)))
		_, err := session.Initialize(params)
		require.NoError(t, err)
		require.NoError(t, session.Open(wolfURI, 1, entries))
		require.NoError(t, session.Open(bearURI, 1, call))
		require.NoError(t, session.Open("uzirworld-script:/hover", 1, hovered))
		completion, err = session.Call("textDocument/completion", entryPosition)
		require.NoError(t, err)
		help, err = session.Call("textDocument/signatureHelp", callPosition)
		require.NoError(t, err)
		hover, err = session.Call("textDocument/hover", hoverPosition)
		require.NoError(t, err)
		return completion, help, hover
	}

	completion, help, hover := ask(t, snippetClient(exampleContextJSON(t)))
	assert.Contains(t, string(completion), `"insertTextFormat":2`)
	assert.Contains(t, string(completion), `$0`)
	assert.Contains(t, string(help), `"label":[`)
	assert.Contains(t, string(help), `"kind":"markdown"`)
	assert.Contains(t, string(hover), `"kind":"markdown"`)

	// A client that announces nothing gets plain text everywhere.
	completion, help, hover = ask(t, map[string]any{
		"capabilities":          map[string]any{},
		"initializationOptions": map[string]any{"defaultContext": exampleContextJSON(t)},
	})
	assert.NotContains(t, string(completion), `"insertTextFormat":2`)
	assert.NotContains(t, string(completion), `$0`)
	assert.NotContains(t, string(help), `"label":[`)
	assert.Contains(t, string(help), `"kind":"plaintext"`)
	assert.Contains(t, string(hover), `"kind":"plaintext"`)

	// The first format of the client's list that the server produces wins.
	params := snippetClient(exampleContextJSON(t))
	params["capabilities"].(map[string]any)["textDocument"].(map[string]any)["hover"] = map[string]any{"contentFormat": []string{"html", "plaintext", "markdown"}}
	_, _, hover = ask(t, params)
	assert.Contains(t, string(hover), `"kind":"plaintext"`)
}

func TestSignatureHelpPastTheDeclaredParameters(t *testing.T) {
	source, position := cursor(t, wolfURI, optionHook("ctx.player.bag:take(items.pelt, 1, ▮"))
	view := diagnose(t, exampleContextJSON(t), source).View
	expected, err := view.SignatureHelp(byteOffset(optionHook("ctx.player.bag:take(items.pelt, 1, ▮")), analysis.SignatureHelpOptions{
		DocumentationFormat: analysis.MarkupMarkdown, LabelOffsetSupport: true,
	})
	require.NoError(t, err)
	require.Equal(t, 2, expected.ActiveParameter, "the analysis reports the parameter count")

	// LSP 3.17 has no encoding for "no active parameter", so the value of
	// the analysis is passed on as it is.
	session := startExample(t)
	require.NoError(t, session.Open(wolfURI, 1, source))
	result, err := session.Call("textDocument/signatureHelp", position)
	require.NoError(t, err)
	assert.Equal(t, encode(t, expected), string(result))

	// A client that announces the newer capability gets the null it defines.
	params := snippetClient(exampleContextJSON(t))
	signature := params["capabilities"].(map[string]any)["textDocument"].(map[string]any)["signatureHelp"].(map[string]any)["signatureInformation"].(map[string]any)
	signature["noActiveParameterSupport"] = true
	newer := start(t, newServer(t, exampleOptions(t)))
	_, err = newer.Initialize(params)
	require.NoError(t, err)
	require.NoError(t, newer.Open(wolfURI, 1, source))
	result, err = newer.Call("textDocument/signatureHelp", position)
	require.NoError(t, err)
	var decoded map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(result, &decoded))
	assert.Equal(t, "null", string(decoded["activeParameter"]))
	assert.Equal(t, encode(t, expected.Signatures), string(decoded["signatures"]))

	// Inside the declared parameters the newer client gets the plain value.
	inside, insidePosition := cursor(t, wolfURI, optionHook("ctx.player.bag:take(items.pelt, ▮"))
	require.NoError(t, newer.Change(wolfURI, 2, inside))
	result, err = newer.Call("textDocument/signatureHelp", insidePosition)
	require.NoError(t, err)
	assert.Contains(t, string(result), `"activeParameter":1`)
}

func TestAQueryAnswersForTheTextItArrivedAt(t *testing.T) {
	session := startExample(t)
	first, position := cursor(t, wolfURI, optionHook("ctx.player.▮"))
	require.NoError(t, session.Open(wolfURI, 1, first))
	pending, err := session.Request("textDocument/completion", position)
	require.NoError(t, err)
	// The edit follows the request on the wire, so the request is answered
	// from version 1 however the two are scheduled.
	require.NoError(t, session.Change(wolfURI, 2, "return 1"))
	result, err := pending.Await()
	require.NoError(t, err)
	assert.Contains(t, completionLabels(t, result), "bag")
}

func TestQueriesRejectWhatTheyCannotLocate(t *testing.T) {
	session := startExample(t)
	require.NoError(t, session.Open(wolfURI, 1, "local clef = \"𝄞\"\nreturn clef"))

	for name, params := range map[string]any{
		"a line past the end":       lsptest.Position(wolfURI, 2, 0),
		"inside a surrogate pair":   lsptest.Position(wolfURI, 0, 15),
		"a negative line":           lsptest.Position(wolfURI, -1, 0),
		"a fractional character":    map[string]any{"textDocument": map[string]any{"uri": wolfURI}, "position": map[string]any{"line": 0, "character": 1.5}},
		"no position":               map[string]any{"textDocument": map[string]any{"uri": wolfURI}},
		"a position without a line": map[string]any{"textDocument": map[string]any{"uri": wolfURI}, "position": map[string]any{"character": 1}},
		"a null character":          map[string]any{"textDocument": map[string]any{"uri": wolfURI}, "position": map[string]any{"line": 0, "character": nil}},
		"a null position":           map[string]any{"textDocument": map[string]any{"uri": wolfURI}, "position": nil},
		"no document":               map[string]any{"position": map[string]any{"line": 0, "character": 0}},
		"a document that is closed": lsptest.Position(bearURI, 0, 0),
		"params that are an array":  []any{wolfURI},
	} {
		for _, method := range []string{"textDocument/completion", "textDocument/hover", "textDocument/signatureHelp"} {
			_, err := session.Call(method, params)
			assert.Equal(t, int(lsp.CodeInvalidParams), responseError(t, err).Code, "%s for %s", method, name)
		}
	}

	// A character past the end of its line is the end of that line, as the
	// protocol defines, whatever terminates the line.
	require.NoError(t, session.Change(wolfURI, 2, "local one = math.pi\nlocal two = math.pi\r\nlocal three = math.pi\rreturn math.pi"))
	for line, length := range []int{19, 19, 21, 14} {
		atEnd, err := session.Call("textDocument/hover", lsptest.Position(wolfURI, line, length))
		require.NoError(t, err)
		require.Contains(t, string(atEnd), "math.pi")
		past, err := session.Call("textDocument/hover", lsptest.Position(wolfURI, line, length+50))
		require.NoError(t, err)
		assert.Equal(t, string(atEnd), string(past), "line %d", line)
	}
	require.NoError(t, session.Change(wolfURI, 3, "local clef = \"𝄞\"\nreturn clef"))

	// The end of the text is a position like any other.
	result, err := session.Call("textDocument/hover", lsptest.Position(wolfURI, 1, 11))
	require.NoError(t, err)
	assert.NotEqual(t, "null", string(result))
}
