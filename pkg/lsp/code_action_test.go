package lsp_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/analysis"
	"github.com/cafecito-games/luascript/pkg/lsp"
	"github.com/cafecito-games/luascript/pkg/lsp/lsptest"
)

// requiredEntriesProfile is the example profile with every entry required.
func requiredEntriesProfile(t testing.TB) *analysis.ValidatedProfile {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(examples, "profile.json"))
	require.NoError(t, err)
	loaded, err := analysis.LoadProfile(data)
	require.NoError(t, err)
	declared := loaded.Profile()
	for name, entry := range declared.Chunk.Entries {
		entry.Required = true
		declared.Chunk.Entries[name] = entry
	}
	profile, err := analysis.ValidateProfile(declared)
	require.NoError(t, err)
	return profile
}

func workspaceEditClient(t testing.TB, documentChanges, workspaceSnippets, completionSnippets bool) map[string]any {
	t.Helper()
	return map[string]any{
		"initializationOptions": map[string]any{"defaultContext": exampleContextJSON(t)},
		"capabilities": map[string]any{
			"workspace": map[string]any{"workspaceEdit": map[string]bool{
				"documentChanges": documentChanges, "snippetEditSupport": workspaceSnippets,
			}},
			"textDocument": map[string]any{"completion": map[string]any{
				"completionItem": map[string]bool{"snippetSupport": completionSnippets},
			}},
		},
	}
}

type sentAction struct {
	Title       string                 `json:"title"`
	Kind        string                 `json:"kind"`
	Diagnostics []json.RawMessage      `json:"diagnostics"`
	IsPreferred bool                   `json:"isPreferred"`
	Edit        analysis.WorkspaceEdit `json:"edit"`
}

// quickFixes asks for the actions of the published diagnostics over the
// whole document, as a client does that sends back what it was pushed.
func quickFixes(t testing.TB, session *lsptest.Session, uri, source string, diagnostics []json.RawMessage, only ...string) []sentAction {
	t.Helper()
	raw := requestQuickFixes(t, session, uri, source, diagnostics, only...)
	var actions []sentAction
	require.NoError(t, json.Unmarshal(raw, &actions))
	require.NotNil(t, actions)
	return actions
}

func requestQuickFixes(t testing.TB, session *lsptest.Session, uri, source string, diagnostics []json.RawMessage, only ...string) json.RawMessage {
	t.Helper()
	everything := map[string]any{
		"start": map[string]any{"line": 0, "character": 0},
		"end":   map[string]any{"line": strings.Count(source, "\n"), "character": 1 << 20},
	}
	result, err := session.Call("textDocument/codeAction", codeActionParams(uri, everything, diagnostics, only...))
	require.NoError(t, err)
	return result
}

// applyChanges applies the edits of an action the way a client does: by
// protocol range against the text the action was computed for.
func applyChanges(t testing.TB, source string, edits []analysis.TextEdit) string {
	t.Helper()
	sourceMap, err := analysis.NewSourceMap([]byte(source))
	require.NoError(t, err)
	for index := len(edits) - 1; index >= 0; index-- {
		span, err := sourceMap.RangeToSpan(edits[index].Range)
		require.NoError(t, err)
		if index > 0 {
			previous, err := sourceMap.RangeToSpan(edits[index-1].Range)
			require.NoError(t, err)
			require.LessOrEqual(t, previous.End, span.Start, "edits are ordered and do not overlap")
		}
		source = source[:span.Start] + edits[index].NewText + source[span.End:]
	}
	return source
}

func TestQuickFixesResolveThePublishedFindings(t *testing.T) {
	tests := map[string]struct {
		source, title, fixed string
		remaining            []string
	}{
		"symbol typo after non-BMP text": {
			source: optionHook("local wolf = '🐺𝄞' ctx.player.bag:take(items.pelte, 1) -- 🐺\nreturn pages.thanks"),
			title:  `Change "pelte" to "pelt"`,
			fixed:  optionHook("local wolf = '🐺𝄞' ctx.player.bag:take(items.pelt, 1) -- 🐺\nreturn pages.thanks"),
		},
		"member typo on a CRLF line": {
			source: strings.ReplaceAll(optionHook("local s = '😀' ctx.plaier.bag:take(items.pelt, 1)\nreturn pages.thanks"), "\n", "\r\n"),
			title:  `Change "plaier" to "player"`,
			fixed:  strings.ReplaceAll(optionHook("local s = '😀' ctx.player.bag:take(items.pelt, 1)\nreturn pages.thanks"), "\n", "\r\n"),
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			session := startExample(t)
			require.NoError(t, session.Open(wolfURI, 1, test.source))
			published, err := session.DiagnosticsAt(wolfURI, 1)
			require.NoError(t, err)
			require.Len(t, published.Diagnostics, 1)

			actions := quickFixes(t, session, wolfURI, test.source, published.Diagnostics)
			require.Len(t, actions, 1)
			action := actions[0]
			assert.Equal(t, test.title, action.Title)
			assert.Equal(t, "quickfix", action.Kind)
			assert.True(t, action.IsPreferred)
			require.Len(t, action.Diagnostics, 1)
			assert.JSONEq(t, string(published.Diagnostics[0]), string(action.Diagnostics[0]), "the action names the diagnostic as it was published")
			require.Len(t, action.Edit.Changes, 1, "only the requested document is edited")

			fixed := applyChanges(t, test.source, action.Edit.Changes[wolfURI])
			assert.Equal(t, test.fixed, fixed)
			require.NoError(t, session.Change(wolfURI, 2, fixed))
			republished, err := session.DiagnosticsAt(wolfURI, 2)
			require.NoError(t, err)
			assert.Empty(t, republished.Diagnostics, "the finding is gone once the edit is applied")
		})
	}
}

func TestQuickFixWorkspaceEditFollowsTheSessionCapability(t *testing.T) {
	server := newServer(t, exampleOptions(t))
	legacy := start(t, server)
	_, err := legacy.Initialize(snippetClient(exampleContextJSON(t)))
	require.NoError(t, err)
	versioned := start(t, server)
	_, err = versioned.Initialize(workspaceEditClient(t, true, true, false))
	require.NoError(t, err)

	source := optionHook("local wolf = '🐺' ctx.player.bag:take(items.pelte, 1)\nreturn pages.thanks")
	fix := func(session *lsptest.Session) analysis.WorkspaceEdit {
		require.NoError(t, session.Open(wolfURI, 7, source))
		published, err := session.DiagnosticsAt(wolfURI, 7)
		require.NoError(t, err)
		require.Len(t, published.Diagnostics, 1)
		actions := quickFixes(t, session, wolfURI, source, published.Diagnostics)
		require.Len(t, actions, 1)
		require.Equal(t, `Change "pelte" to "pelt"`, actions[0].Title)
		return actions[0].Edit
	}
	legacyEdit := fix(legacy)
	require.Nil(t, legacyEdit.DocumentChanges)
	require.Len(t, legacyEdit.Changes, 1)
	require.Len(t, legacyEdit.Changes[wolfURI], 1)

	versionedEdit := fix(versioned)
	require.Nil(t, versionedEdit.Changes)
	require.Equal(t, []analysis.TextDocumentEdit{{
		TextDocument: analysis.VersionedTextDocumentIdentifier{URI: wolfURI, Version: 7},
		Edits:        legacyEdit.Changes[wolfURI],
	}}, versionedEdit.DocumentChanges)
	want := strings.Replace(source, "items.pelte", "items.pelt", 1)
	assert.Equal(t, want, applyChanges(t, source, legacyEdit.Changes[wolfURI]))
	assert.Equal(t, want, applyChanges(t, source, versionedEdit.DocumentChanges[0].Edits))
}

func TestDelayedContributorEditsKeepTheCapturedVersion(t *testing.T) {
	started := make(chan lsp.Document, 1)
	release := make(chan struct{})
	edits := []analysis.TextEdit{
		{Range: analysis.Range{Start: analysis.Position{Character: 6}, End: analysis.Position{Character: 9}}, NewText: "hook"},
		{Range: analysis.Range{Start: analysis.Position{Line: 1, Character: 7}, End: analysis.Position{Line: 1, Character: 10}}, NewText: "hook -- $0"},
	}
	options := exampleOptions(t)
	options.Contributors = []lsp.Contributor{{
		Name: "held",
		CodeActions: func(ctx context.Context, request lsp.CodeActionRequest) ([]lsp.CodeAction, error) {
			started <- request.Document
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return []lsp.CodeAction{
				{
					Title: `Define entry "on_option_chosen"`, Kind: lsp.CodeActionQuickFix, Edits: edits,
					Diagnostics: []analysis.Diagnostic{{Code: analysis.CodeMissingEntry, Data: analysis.MissingEntryData{Entry: "on_option_chosen"}}},
				},
				{Title: "Run", Command: &lsp.Command{Title: "Run", Command: "held.run"}},
			}, nil
		},
	}}
	session := start(t, newServer(t, options))
	_, err := session.Initialize(editPreviewClient(t, true, true, true, true, true))
	require.NoError(t, err)
	require.NoError(t, session.Open(wolfURI, 7, clean))
	pending, err := session.Request("textDocument/codeAction", codeActionParams(wolfURI, wholeLine(0), nil))
	require.NoError(t, err)
	select {
	case document := <-started:
		require.Equal(t, 7, document.Version)
		require.Equal(t, clean, document.View.Syntax().Source())
	case <-time.After(5 * time.Second):
		t.Fatal("the code action did not reach the contributor")
	}
	const newer = "local other = {}\nreturn other"
	require.NoError(t, session.Change(wolfURI, 8, newer))
	_, err = session.DiagnosticsAt(wolfURI, 8)
	require.NoError(t, err)
	close(release)

	result, err := pending.Await()
	require.NoError(t, err)
	var actions []json.RawMessage
	require.NoError(t, json.Unmarshal(result, &actions))
	require.Len(t, actions, 2)
	var wireEdit map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(mustField(t, actions[0], "edit"), &wireEdit))
	require.Len(t, wireEdit, 1)
	require.Contains(t, wireEdit, "documentChanges")
	var action sentAction
	require.NoError(t, json.Unmarshal(actions[0], &action))
	require.Equal(t, `Define entry "on_option_chosen"`, action.Title)
	require.Nil(t, action.Edit.Changes)
	require.Equal(t, []analysis.TextDocumentEdit{{
		TextDocument: analysis.VersionedTextDocumentIdentifier{URI: wolfURI, Version: 7},
		Edits:        edits,
	}}, action.Edit.DocumentChanges)
	plainEdit, err := json.Marshal(action.Edit)
	require.NoError(t, err)
	assert.JSONEq(t, string(plainEdit), string(mustField(t, actions[0], "edit")))
	assert.JSONEq(t, `{"title":"Run","command":{"title":"Run","command":"held.run"}}`, string(actions[1]))

	apply := func(version int, source string) (string, bool) {
		edit := action.Edit.DocumentChanges[0]
		current := analysis.VersionedTextDocumentIdentifier{URI: wolfURI, Version: version}
		if current != edit.TextDocument {
			return source, false
		}
		return applyChanges(t, source, edit.Edits), true
	}
	text, applied := apply(7, clean)
	require.True(t, applied)
	assert.Equal(t, "local hook = {}\nreturn hook -- $0", text)
	text, applied = apply(8, newer)
	require.False(t, applied)
	assert.Equal(t, newer, text)
}

func TestMissingEntryQuickFixFollowsTheWorkspaceEditCapabilities(t *testing.T) {
	server := newServer(t, lsp.Options{Profile: requiredEntriesProfile(t), Limits: immediate()})
	const before = "local npc = {}\r\nfunction npc.on_notice(ctx)\r\nend\r\n"
	const definition = "function npc.on_option_chosen(ctx, option)"
	drafts := []struct {
		name, prefix, indent string
		character            int
	}{
		{name: "indented return", prefix: "\t  ", indent: "\t  ", character: 3},
		{name: "return after non-BMP text", prefix: "local label = '🐺' ", character: 19},
	}
	for _, documentChanges := range []bool{false, true} {
		for _, workspaceSnippets := range []bool{false, true} {
			for _, completionSnippets := range []bool{false, true} {
				name := fmt.Sprintf("documentChanges=%t/snippetEditSupport=%t/completionSnippetSupport=%t",
					documentChanges, workspaceSnippets, completionSnippets)
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					for _, draft := range drafts {
						t.Run(draft.name, func(t *testing.T) {
							session := start(t, server)
							_, err := session.Initialize(workspaceEditClient(t, documentChanges, workspaceSnippets, completionSnippets))
							require.NoError(t, err)
							source := before + draft.prefix + "return npc\r\n"
							require.NoError(t, session.Open(wolfURI, 7, source))
							published, err := session.DiagnosticsAt(wolfURI, 7)
							require.NoError(t, err)
							require.Equal(t, []string{"missing-entry"}, diagnosticCodes(t, published))
							raw := requestQuickFixes(t, session, wolfURI, source, published.Diagnostics)
							var actions []json.RawMessage
							require.NoError(t, json.Unmarshal(raw, &actions))
							require.Len(t, actions, 1)
							assert.JSONEq(t, `"Define entry \"on_option_chosen\""`, string(mustField(t, actions[0], "title")))

							position := analysis.Position{Line: 3, Character: draft.character}
							insertion := analysis.Range{Start: position, End: position}
							body := "\r\n" + draft.indent + "\t"
							end := "\r\n" + draft.indent + "end\r\n" + draft.indent
							plain := definition + body + end
							fixed := applyMissingEntryWireEdit(t, source, mustField(t, actions[0], "edit"), insertion, plain,
								definition+body+"$0"+end, documentChanges, workspaceSnippets)
							assert.Equal(t, before+draft.prefix+plain+"return npc\r\n", fixed)
							require.NoError(t, session.Change(wolfURI, 8, fixed))
							republished, err := session.DiagnosticsAt(wolfURI, 8)
							require.NoError(t, err)
							assert.NotContains(t, diagnosticCodes(t, republished), "missing-entry")
							assert.NotContains(t, diagnosticCodes(t, republished), "compile-error")
							assert.Empty(t, quickFixes(t, session, wolfURI, fixed, published.Diagnostics))
						})
					}
				})
			}
		}
	}
}

func applyMissingEntryWireEdit(t *testing.T, source string, wireEdit json.RawMessage, insertion analysis.Range, plain, snippet string, documentChanges, workspaceSnippets bool) string {
	t.Helper()
	var documentChange []struct {
		TextDocument analysis.VersionedTextDocumentIdentifier `json:"textDocument"`
		Edits        []json.RawMessage                        `json:"edits"`
	}
	want := map[string]any{"changes": map[string][]analysis.TextEdit{wolfURI: {{Range: insertion, NewText: plain}}}}
	var edit analysis.TextEdit
	if documentChanges {
		require.NoError(t, json.Unmarshal(mustField(t, wireEdit, "documentChanges"), &documentChange))
		require.Len(t, documentChange, 1)
		require.Len(t, documentChange[0].Edits, 1)
		version := analysis.VersionedTextDocumentIdentifier{URI: wolfURI, Version: 7}
		wantEdit := map[string]any{"range": insertion, "newText": plain}
		if workspaceSnippets {
			wantEdit = map[string]any{"range": insertion, "snippet": map[string]string{"kind": "snippet", "value": snippet}}
			var snippetEdit struct {
				Range   analysis.Range `json:"range"`
				Snippet struct {
					Value string `json:"value"`
				} `json:"snippet"`
			}
			require.NoError(t, json.Unmarshal(documentChange[0].Edits[0], &snippetEdit))
			require.Equal(t, 1, strings.Count(snippetEdit.Snippet.Value, "$0"))
			edit = analysis.TextEdit{Range: snippetEdit.Range, NewText: strings.Replace(snippetEdit.Snippet.Value, "$0", "", 1)}
		} else {
			require.NoError(t, json.Unmarshal(documentChange[0].Edits[0], &edit))
		}
		want = map[string]any{"documentChanges": []any{map[string]any{"textDocument": version, "edits": []any{wantEdit}}}}
	} else {
		var changes map[string][]analysis.TextEdit
		require.NoError(t, json.Unmarshal(mustField(t, wireEdit, "changes"), &changes))
		require.Len(t, changes[wolfURI], 1)
		edit = changes[wolfURI][0]
	}
	encoded, err := json.Marshal(want)
	require.NoError(t, err)
	assert.JSONEq(t, string(encoded), string(wireEdit))
	assert.Equal(t, plain, edit.NewText)
	return applyChanges(t, source, []analysis.TextEdit{edit})
}

func TestMissingEntrySnippetsStillRequireOneSafeInsertionPoint(t *testing.T) {
	server := newServer(t, lsp.Options{Profile: requiredEntriesProfile(t), Limits: immediate()})
	session := start(t, server)
	_, err := session.Initialize(workspaceEditClient(t, true, true, true))
	require.NoError(t, err)
	const unambiguous = "local npc = {}\nfunction npc.on_notice(ctx) end\nreturn npc"
	require.NoError(t, session.Open(wolfURI, 1, unambiguous))
	old, err := session.DiagnosticsAt(wolfURI, 1)
	require.NoError(t, err)
	require.Equal(t, []string{"missing-entry"}, diagnosticCodes(t, old))
	assert.Len(t, quickFixes(t, session, wolfURI, unambiguous, old.Diagnostics), 1)

	const moved = "\n" + unambiguous
	require.NoError(t, session.Change(wolfURI, 2, moved))
	current, err := session.DiagnosticsAt(wolfURI, 2)
	require.NoError(t, err)
	require.Equal(t, []string{"missing-entry"}, diagnosticCodes(t, current))
	assert.Empty(t, quickFixes(t, session, wolfURI, moved, old.Diagnostics))
	assert.Len(t, quickFixes(t, session, wolfURI, moved, current.Diagnostics), 1)

	const ambiguous = "local npc = {}\nfunction npc.on_notice(ctx) end\nif true then return npc end\nreturn npc"
	require.NoError(t, session.Change(wolfURI, 3, ambiguous))
	current, err = session.DiagnosticsAt(wolfURI, 3)
	require.NoError(t, err)
	require.Contains(t, diagnosticCodes(t, current), "missing-entry")
	assert.Empty(t, quickFixes(t, session, wolfURI, ambiguous, current.Diagnostics))
}

func TestStaleDiagnosticsGetNoQuickFix(t *testing.T) {
	session := startExample(t)
	source := optionHook("ctx.player.bag:take(items.pelte, 1)\nreturn pages.thanks")
	require.NoError(t, session.Open(wolfURI, 1, source))
	published, err := session.DiagnosticsAt(wolfURI, 1)
	require.NoError(t, err)
	require.Len(t, published.Diagnostics, 1)
	require.Len(t, quickFixes(t, session, wolfURI, source, published.Diagnostics), 1)

	t.Run("after the text moved the token", func(t *testing.T) {
		moved := optionHook("  ctx.player.bag:take(items.pelte, 1)\nreturn pages.thanks")
		require.NoError(t, session.Change(wolfURI, 2, moved))
		assert.Empty(t, quickFixes(t, session, wolfURI, moved, published.Diagnostics), "the range belongs to version 1")
		current, err := session.DiagnosticsAt(wolfURI, 2)
		require.NoError(t, err)
		assert.Len(t, quickFixes(t, session, wolfURI, moved, current.Diagnostics), 1)
		require.NoError(t, session.Change(wolfURI, 3, source))
	})

	t.Run("after the context took the suggestion away", func(t *testing.T) {
		require.NoError(t, session.SetContext(wolfURI, withoutItems(t)))
		assert.Empty(t, quickFixes(t, session, wolfURI, source, published.Diagnostics), "pelt is no longer a symbol")
		require.NoError(t, session.SetContext(wolfURI, exampleContextJSON(t)))
		assert.Len(t, quickFixes(t, session, wolfURI, source, published.Diagnostics), 1)
	})

	t.Run("a second document keeps its own answer", func(t *testing.T) {
		require.NoError(t, session.Open(bearURI, 1, clean))
		assert.Empty(t, quickFixes(t, session, bearURI, clean, published.Diagnostics))
		assert.Len(t, quickFixes(t, session, wolfURI, source, published.Diagnostics), 1)
	})

	t.Run("altered data and foreign diagnostics", func(t *testing.T) {
		var diagnostic map[string]any
		require.NoError(t, json.Unmarshal(published.Diagnostics[0], &diagnostic))
		resend := func(change func(map[string]any)) []json.RawMessage {
			var copied map[string]any
			require.NoError(t, json.Unmarshal(published.Diagnostics[0], &copied))
			change(copied)
			encoded, err := json.Marshal(copied)
			require.NoError(t, err)
			return []json.RawMessage{encoded}
		}
		assert.Empty(t, quickFixes(t, session, wolfURI, source, resend(func(sent map[string]any) {
			sent["data"].(map[string]any)["suggestion"] = "print"
		})), "the client cannot choose the replacement")
		assert.Empty(t, quickFixes(t, session, wolfURI, source, resend(func(sent map[string]any) { sent["code"] = "unknown-member" })))
		assert.Empty(t, quickFixes(t, session, wolfURI, source, resend(func(sent map[string]any) { sent["source"] = "another server" })))
		assert.Empty(t, quickFixes(t, session, wolfURI, source, resend(func(sent map[string]any) { sent["data"] = nil })), "null data is not the published data")
		withoutData := quickFixes(t, session, wolfURI, source, resend(func(sent map[string]any) { delete(sent, "data") }))
		require.Len(t, withoutData, 1, "a client that drops data still names a current diagnostic")
		assert.JSONEq(t, string(published.Diagnostics[0]), string(withoutData[0].Diagnostics[0]))
	})

	t.Run("kinds and ranges", func(t *testing.T) {
		assert.Len(t, quickFixes(t, session, wolfURI, source, published.Diagnostics, "quickfix"), 1)
		assert.Empty(t, quickFixes(t, session, wolfURI, source, published.Diagnostics, "refactor"))
		result, err := session.Call("textDocument/codeAction", codeActionParams(wolfURI, wholeLine(0), published.Diagnostics))
		require.NoError(t, err)
		assert.Equal(t, "[]", string(result), "the finding is on another line")
		result, err = session.Call("textDocument/codeAction", codeActionParams(wolfURI, wholeLine(2), nil))
		require.NoError(t, err)
		assert.Equal(t, "[]", string(result), "no diagnostic was sent")
	})
}

func TestQuickFixesComeBeforeContributedActions(t *testing.T) {
	session, _ := startContributing(t, lsp.Limits{}, marker("zeta", "pelte"), marker("alpha", "take"))
	source := optionHook("ctx.player.bag:take(items.pelte, 1)\nreturn pages.thanks")
	require.NoError(t, session.Open(wolfURI, 1, source))
	published, err := session.DiagnosticsAt(wolfURI, 1)
	require.NoError(t, err)

	ask := func() string {
		result, err := session.Call("textDocument/codeAction", codeActionParams(wolfURI, wholeLine(2), published.Diagnostics))
		require.NoError(t, err)
		return string(result)
	}
	first := ask()
	assert.Equal(t, []string{`Change "pelte" to "pelt"`, "zeta removes pelte", "alpha removes take"}, actionTitles(t, json.RawMessage(first)))
	for range 5 {
		assert.Equal(t, first, ask(), "identical requests answer with identical bytes")
	}
}
