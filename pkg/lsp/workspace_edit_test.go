package lsp_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/analysis"
	"github.com/cafecito-games/luascript/pkg/lsp"
	"github.com/cafecito-games/luascript/pkg/lsp/lsptest"
)

func editPreviewClient(t testing.TB, versioned, workspaceAnnotations, rename, codeAction, snippets bool) map[string]any {
	t.Helper()
	workspaceEdit := map[string]any{
		"documentChanges": versioned, "snippetEditSupport": snippets,
	}
	if workspaceAnnotations {
		workspaceEdit["changeAnnotationSupport"] = map[string]any{}
	}
	return map[string]any{
		"initializationOptions": map[string]any{"defaultContext": exampleContextJSON(t)},
		"capabilities": map[string]any{
			"workspace": map[string]any{"workspaceEdit": workspaceEdit},
			"textDocument": map[string]any{
				"rename":     map[string]bool{"honorsChangeAnnotations": rename},
				"codeAction": map[string]bool{"honorsChangeAnnotations": codeAction},
			},
		},
	}
}

func previewWorkspaceEditCapabilities(params map[string]any) map[string]any {
	return params["capabilities"].(map[string]any)["workspace"].(map[string]any)["workspaceEdit"].(map[string]any)
}

func TestWorkspaceEditAnnotationsFollowEachSessionCapability(t *testing.T) {
	server := newServer(t, lsp.Options{Profile: requiredEntriesProfile(t), Limits: immediate()})
	const source = "local npc = {}\r\nfunction npc.on_notice(ctx)\r\n\tlocal count = 1\r\n" +
		"\tlocal wolf = '🐺' local item = items.pelte local copy = count\r\n\tlocal other = count\r\nend\r\nreturn npc"
	const version = 7
	const hook = "function npc.on_option_chosen(ctx, option)\r\n\t"
	const hookEnd = "\r\nend\r\n"
	sourceMap, err := analysis.NewSourceMap([]byte(source))
	require.NoError(t, err)

	for mask := range 32 {
		versioned, workspaceAnnotations := mask&1 != 0, mask&2 != 0
		rename, codeAction, snippets := mask&4 != 0, mask&8 != 0, mask&16 != 0
		name := fmt.Sprintf("versioned=%t/workspaceAnnotations=%t/rename=%t/codeAction=%t/snippets=%t",
			versioned, workspaceAnnotations, rename, codeAction, snippets)
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			session := start(t, server)
			params := editPreviewClient(t, versioned, workspaceAnnotations, rename, codeAction, snippets)
			if mask == 0 {
				previewWorkspaceEditCapabilities(params)["metadataSupport"] = true
			}
			_, err := session.Initialize(params)
			require.NoError(t, err)
			require.NoError(t, session.Open(wolfURI, version, source))
			published, err := session.DiagnosticsAt(wolfURI, version)
			require.NoError(t, err)
			require.ElementsMatch(t, []string{"missing-entry", "unknown-symbol"}, diagnosticCodes(t, published))

			editAt := func(offset, length int, text string) map[string]any {
				span, err := sourceMap.SpanToRange(analysis.Span{Start: offset, End: offset + length})
				require.NoError(t, err)
				return map[string]any{"range": span, "newText": text}
			}
			checkEdit := func(wire json.RawMessage, annotated bool, label, description string, edits ...map[string]any) {
				t.Helper()
				want := map[string]any{"changes": map[string]any{wolfURI: edits}}
				if versioned {
					want = map[string]any{"documentChanges": []any{map[string]any{
						"textDocument": analysis.VersionedTextDocumentIdentifier{URI: wolfURI, Version: version},
						"edits":        edits,
					}}}
				}
				if annotated {
					want["changeAnnotations"] = map[string]any{"operation": map[string]any{"label": label, "description": description}}
					for _, edit := range edits {
						edit["annotationId"] = "operation"
					}
				}
				encoded, err := json.Marshal(want)
				require.NoError(t, err)
				assert.JSONEq(t, string(encoded), string(wire))
			}
			position := lsptest.Position(wolfURI, 2, 8)
			renamed, err := session.Call("textDocument/rename", with(position, map[string]any{"newName": "total"}))
			require.NoError(t, err)
			checkEdit(renamed, versioned && workspaceAnnotations && rename,
				"Rename local", "Rename the declaration and all references to this local.",
				editAt(strings.Index(source, "count"), len("count"), "total"),
				editAt(strings.Index(source, "count\r\n"), len("count"), "total"),
				editAt(strings.LastIndex(source, "count"), len("count"), "total"))
			noOp, err := session.Call("textDocument/rename", with(position, map[string]any{"newName": "count"}))
			require.NoError(t, err)
			assert.Equal(t, "null", string(noOp))

			entireDocument := map[string]any{
				"start": analysis.Position{}, "end": analysis.Position{Line: 6, Character: len("return npc")},
			}
			pending, err := session.Request("textDocument/codeAction", codeActionParams(wolfURI, entireDocument, published.Diagnostics))
			require.NoError(t, err)
			require.NoError(t, session.Change(wolfURI, version+1, "return {}"))
			raw, err := pending.Await()
			require.NoError(t, err)
			var actions []json.RawMessage
			require.NoError(t, json.Unmarshal(raw, &actions))
			require.Len(t, actions, 2)
			byTitle := make(map[string]json.RawMessage, len(actions))
			for _, action := range actions {
				var title string
				require.NoError(t, json.Unmarshal(mustField(t, action, "title"), &title))
				byTitle[title] = mustField(t, action, "edit")
			}
			annotated := versioned && workspaceAnnotations && codeAction
			checkEdit(byTitle[`Change "pelte" to "pelt"`], annotated, "Correct typo", "Replace the mistaken name with the suggested name.",
				editAt(strings.Index(source, "pelte"), len("pelte"), "pelt"))
			missing := editAt(strings.Index(source, "return npc"), 0, hook+hookEnd)
			if versioned && snippets {
				delete(missing, "newText")
				missing["snippet"] = map[string]string{"kind": "snippet", "value": hook + "$0" + hookEnd}
			}
			checkEdit(byTitle[`Define entry "on_option_chosen"`], annotated, "Insert missing hook",
				"Insert an empty hook with the parameters declared by the host profile.", missing)

			require.NoError(t, session.End())
			for _, message := range session.Received() {
				assert.NotEqual(t, "workspace/applyEdit", message.Method)
			}
		})
	}
}

func TestWorkspaceEditAnnotationCapabilityRequiresAnObject(t *testing.T) {
	server := newServer(t, exampleOptions(t))
	params := editPreviewClient(t, true, false, true, true, false)
	workspaceEdit := previewWorkspaceEditCapabilities(params)
	workspaceEdit["changeAnnotationSupport"] = true
	_, err := start(t, server).Initialize(params)
	var failure *lsptest.Error
	require.ErrorAs(t, err, &failure)
	assert.Equal(t, int(lsp.CodeInvalidParams), failure.Code)

	workspaceEdit["changeAnnotationSupport"] = nil
	session := start(t, server)
	_, err = session.Initialize(params)
	require.NoError(t, err)
	require.NoError(t, session.Open(wolfURI, 1, "local count = 1"))
	rename := with(lsptest.Position(wolfURI, 0, 8), map[string]any{"newName": "total"})
	result, err := session.Call("textDocument/rename", rename)
	require.NoError(t, err)
	assert.JSONEq(t, `{"documentChanges":[{"textDocument":{"uri":"uzirworld-script:/wolf-hunt","version":1},"edits":[
		{"range":{"start":{"line":0,"character":6},"end":{"line":0,"character":11}},"newText":"total"}
	]}]}`, string(result))
}
