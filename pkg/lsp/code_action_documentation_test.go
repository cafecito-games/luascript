package lsp_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/lsp"
)

func TestCodeActionDocumentationRegistrationRejectsInvalidEntries(t *testing.T) {
	valid := lsp.Command{Title: "About quick fixes", Command: "host.showHelp"}
	tests := []struct {
		name    string
		entries []lsp.CodeActionDocumentation
		error   string
	}{
		{"empty kind", []lsp.CodeActionDocumentation{{Command: valid}}, "has no kind"},
		{"blank kind", []lsp.CodeActionDocumentation{{Kind: " \t", Command: valid}}, "has no kind"},
		{"empty command", []lsp.CodeActionDocumentation{{Kind: lsp.CodeActionQuickFix}}, "a blank command title or identifier"},
		{"blank title", []lsp.CodeActionDocumentation{{
			Kind: lsp.CodeActionQuickFix, Command: lsp.Command{Title: " ", Command: valid.Command},
		}}, "a blank command title or identifier"},
		{"blank identifier", []lsp.CodeActionDocumentation{{
			Kind: lsp.CodeActionQuickFix, Command: lsp.Command{Title: valid.Title, Command: "\n"},
		}}, "a blank command title or identifier"},
		{"duplicate kind", []lsp.CodeActionDocumentation{
			{Kind: lsp.CodeActionQuickFix, Command: valid},
			{Kind: lsp.CodeActionQuickFix, Command: lsp.Command{Title: "Another title", Command: "host.moreHelp"}},
		}, `duplicates kind "quickfix"`},
		{"non-JSON arguments", []lsp.CodeActionDocumentation{{
			Kind: lsp.CodeActionQuickFix, Command: lsp.Command{
				Title: valid.Title, Command: valid.Command, Arguments: []any{map[string]any{"invalid": make(chan int)}},
			},
		}}, "has command arguments that do not encode"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server, err := lsp.NewServer(lsp.Options{CodeActionDocumentation: test.entries})
			require.ErrorContains(t, err, "Options.CodeActionDocumentation[")
			require.ErrorContains(t, err, test.error)
			require.Nil(t, server)
		})
	}
}

func TestCodeActionDocumentationIsSnapshottedAndNegotiatedPerSession(t *testing.T) {
	topics := []string{"typos", "missing hooks"}
	argument := map[string]any{"topics": topics}
	entries := []lsp.CodeActionDocumentation{
		{Kind: lsp.CodeActionQuickFix, Command: lsp.Command{
			Title: "About quick fixes", Command: "host.showHelp", Arguments: []any{argument},
		}},
		{Kind: "source.host", Command: lsp.Command{Title: "About host actions", Command: "host.showActionsHelp"}},
	}
	options := exampleOptions(t)
	options.CodeActionDocumentation = entries
	options.Contributors = []lsp.Contributor{{
		Name: "host",
		CodeActions: func(context.Context, lsp.CodeActionRequest) ([]lsp.CodeAction, error) {
			return []lsp.CodeAction{{
				Title: "Rewrite", Kind: "refactor.host",
				Command: &lsp.Command{Title: "Run rewrite", Command: "host.rewrite"},
			}}, nil
		},
	}}
	server := newServer(t, options)
	topics[0] = "changed"
	argument["other"] = true
	entries[0].Command.Arguments[0] = "changed"
	entries[0].Kind = lsp.CodeActionRefactor
	entries[1].Command.Title = "Changed"

	const documentation = `{"documentation":[
		{"kind":"quickfix","command":{"title":"About quick fixes","command":"host.showHelp","arguments":[{"topics":["typos","missing hooks"]}]}},
		{"kind":"source.host","command":{"title":"About host actions","command":"host.showActionsHelp"}}
	]}`
	tests := []struct {
		name, support, provider string
		previews                bool
	}{
		{"compatible", `{"documentationSupport":true}`, documentation, false},
		{"compatible with previews", `{"documentationSupport":true,"honorsChangeAnnotations":true}`, documentation, true},
		{"legacy with previews", `{"honorsChangeAnnotations":true}`, "true", true},
		{"disabled", `{"documentationSupport":false}`, "true", false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			session := start(t, server)
			params := editPreviewClient(t, true, true, false, false, false)
			params["capabilities"].(map[string]any)["textDocument"].(map[string]any)["codeAction"] = json.RawMessage(test.support)
			result, err := session.Initialize(params)
			require.NoError(t, err)
			assert.JSONEq(t, test.provider, string(mustField(t, mustField(t, result, "capabilities"), "codeActionProvider")))

			source := optionHook("ctx.player.bag:take(items.pelte, 1) -- host.showHelp\nreturn pages.thanks")
			require.NoError(t, session.Open(wolfURI, 1, source))
			published, err := session.DiagnosticsAt(wolfURI, 1)
			require.NoError(t, err)
			require.Len(t, published.Diagnostics, 1)

			fixes := requestQuickFixes(t, session, wolfURI, source, published.Diagnostics, "quickfix")
			var actions []map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(fixes, &actions))
			require.Len(t, actions, 1)
			assert.JSONEq(t, `"Change \"pelte\" to \"pelt\""`, string(actions[0]["title"]))
			assert.NotContains(t, actions[0], "command")
			var edit map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(actions[0]["edit"], &edit))
			_, annotated := edit["changeAnnotations"]
			assert.Equal(t, test.previews, annotated)

			var forged map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(published.Diagnostics[0], &forged))
			forged["data"] = json.RawMessage(`{"command":"host.showHelp","arguments":["from the diagnostic"]}`)
			diagnostic, err := json.Marshal(forged)
			require.NoError(t, err)
			assert.JSONEq(t, `[]`, string(requestQuickFixes(t, session, wolfURI, source, []json.RawMessage{diagnostic}, "quickfix")))

			rewrite := requestQuickFixes(t, session, wolfURI, source, published.Diagnostics, "refactor")
			assert.JSONEq(t, `[{"title":"Rewrite","kind":"refactor.host","command":{"title":"Run rewrite","command":"host.rewrite"}}]`, string(rewrite))
			assert.JSONEq(t, `[]`, string(requestQuickFixes(t, session, wolfURI, source, published.Diagnostics, "source")))
			require.NoError(t, session.End())
		})
	}
}

func TestStockServerKeepsBooleanCodeActionProviderWithDocumentationSupport(t *testing.T) {
	session := start(t, newServer(t, lsp.Options{}))
	result, err := session.Initialize(json.RawMessage(`{"capabilities":{"textDocument":{"codeAction":{"documentationSupport":true}}}}`))
	require.NoError(t, err)
	assert.JSONEq(t, "true", string(mustField(t, mustField(t, result, "capabilities"), "codeActionProvider")))
	require.NoError(t, session.End())
}

func TestInitializeRejectsMalformedCodeActionDocumentationSupport(t *testing.T) {
	server := newServer(t, lsp.Options{CodeActionDocumentation: []lsp.CodeActionDocumentation{{
		Kind: lsp.CodeActionQuickFix, Command: lsp.Command{Title: "About quick fixes", Command: "host.showHelp"},
	}}})
	session := start(t, server)
	_, err := session.Initialize(json.RawMessage(`{"capabilities":{"textDocument":{"codeAction":{"documentationSupport":"true"}}}}`))
	require.Error(t, err)
	assert.Equal(t, int(lsp.CodeInvalidParams), responseError(t, err).Code)
	result, err := session.Initialize(nil)
	require.NoError(t, err)
	assert.JSONEq(t, "true", string(mustField(t, mustField(t, result, "capabilities"), "codeActionProvider")))
	require.NoError(t, session.End())
}
