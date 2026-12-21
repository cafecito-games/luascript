package lsp_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/analysis"
	"github.com/cafecito-games/luascript/pkg/headless"
	"github.com/cafecito-games/luascript/pkg/lsp"
	"github.com/cafecito-games/luascript/pkg/lsp/lsptest"
)

const inlineMethod = "textDocument/inlineCompletion"

func inlineClient(t testing.TB, supportsInline bool) map[string]any {
	t.Helper()
	document := map[string]any{}
	if supportsInline {
		document["inlineCompletion"] = map[string]any{}
	}
	return map[string]any{
		"capabilities":          map[string]any{"textDocument": document},
		"initializationOptions": map[string]any{"defaultContext": exampleContextJSON(t)},
	}
}

func TestInlineCompletionCapabilityIsSessionSpecific(t *testing.T) {
	server := newServer(t, exampleOptions(t))
	legacy := start(t, server)
	compatible := start(t, server)
	capabilities := func(session *lsptest.Session, supported bool) map[string]any {
		initialized, err := session.Initialize(inlineClient(t, supported))
		require.NoError(t, err)
		var decoded struct {
			Capabilities map[string]any `json:"capabilities"`
		}
		require.NoError(t, json.Unmarshal(initialized, &decoded))
		return decoded.Capabilities
	}
	standard, extended := capabilities(legacy, false), capabilities(compatible, true)
	assert.NotContains(t, standard, "inlineCompletionProvider")
	assert.Equal(t, map[string]any{}, extended["inlineCompletionProvider"])
	delete(extended, "inlineCompletionProvider")
	assert.Equal(t, standard, extended)

	source, params := cursor(t, wolfURI, "local npc = {}\nfunction npc.on_no▮\nreturn npc")
	require.NoError(t, compatible.Open(wolfURI, 1, source))
	require.NoError(t, legacy.Open(wolfURI, 1, source))
	params["context"] = map[string]any{"triggerKind": analysis.InlineCompletionAutomatic}
	_, err := legacy.Call(inlineMethod, params)
	assert.EqualValues(t, lsp.CodeMethodNotFound, responseError(t, err).Code)
	result, err := compatible.Call(inlineMethod, params)
	require.NoError(t, err)
	assert.JSONEq(t, `[{"insertText":{"kind":"snippet","value":"on_notice(ctx)\n\t$0\nend"},
		"range":{"start":{"line":1,"character":13},"end":{"line":1,"character":18}}}]`, string(result))
}

func TestInlineCompletionExtendsSelectedCompletionFromUTF16WireInput(t *testing.T) {
	session := start(t, newServer(t, exampleOptions(t)))
	_, err := session.Initialize(inlineClient(t, true))
	require.NoError(t, err)
	marked := optionHook("local x = '🐺' ctx.player.bag:ta▮ke")
	source, _ := cursor(t, wolfURI, marked)
	require.NoError(t, session.Open(wolfURI, 1, source))

	// This transcript is produced by the same headless encoder used by the
	// CLI-versus-LSP parity runner. Verify and replay its exact bytes.
	encoded, err := os.ReadFile("testdata/inline_completion_request.json")
	require.NoError(t, err)
	query, ok := headless.Lookup("inline-completion")
	require.True(t, ok)
	sourceMap, err := analysis.NewSourceMap([]byte(source))
	require.NoError(t, err)
	offset := byteOffset(marked)
	params, err := query.RequestParams(wolfURI, sourceMap, offset, headless.Arguments{
		"triggerKind": int(analysis.InlineCompletionAutomatic), "selectedStart": offset - 2, "selectedEnd": offset + 2, "selectedText": "take",
	})
	require.NoError(t, err)
	generated, err := json.MarshalIndent(lsptest.RequestMessage(900, inlineMethod, params), "", "  ")
	require.NoError(t, err)
	assert.Equal(t, append(generated, '\n'), encoded)
	require.NoError(t, session.WriteMessage(encoded))
	response, err := session.AwaitMessage("the inline completion", func(message lsptest.Message) bool {
		return message.IsResponse() && string(message.ID) == "900"
	})
	require.NoError(t, err)
	require.Nil(t, response.Error)
	assert.JSONEq(t, `[{"insertText":{"kind":"snippet","value":"take(${1:item}, ${2:count})"},
		"range":{"start":{"line":2,"character":30},"end":{"line":2,"character":34}}}]`, string(response.Result))

	context := params["context"].(map[string]any)
	selection := context["selectedCompletionInfo"].(map[string]any)
	selection["text"] = "talk"
	result, err := session.Call(inlineMethod, params)
	require.NoError(t, err)
	assert.Equal(t, "[]", string(result))
	delete(context, "selectedCompletionInfo")
	result, err = session.Call(inlineMethod, params)
	require.NoError(t, err)
	assert.Equal(t, string(response.Result), string(result))
}

func TestInlineCompletionRejectsMalformedContextAndSelectedRange(t *testing.T) {
	session := start(t, newServer(t, exampleOptions(t)))
	_, err := session.Initialize(inlineClient(t, true))
	require.NoError(t, err)
	source, params := cursor(t, wolfURI, optionHook("local x = '🐺' ctx.player.bag:ta▮ke"))
	require.NoError(t, session.Open(wolfURI, 1, source))
	for name, context := range map[string]json.RawMessage{
		"absent":         nil,
		"null":           json.RawMessage(`null`),
		"missing":        json.RawMessage(`{}`),
		"unknown":        json.RawMessage(`{"triggerKind":3}`),
		"zero":           json.RawMessage(`{"triggerKind":0}`),
		"fraction":       json.RawMessage(`{"triggerKind":1.5}`),
		"null trigger":   json.RawMessage(`{"triggerKind":null}`),
		"null selection": json.RawMessage(`{"triggerKind":1,"selectedCompletionInfo":null}`),
		"missing text":   json.RawMessage(`{"triggerKind":1,"selectedCompletionInfo":{"range":{"start":{"line":2,"character":30},"end":{"line":2,"character":34}}}}`),
		"missing range":  json.RawMessage(`{"triggerKind":1,"selectedCompletionInfo":{"text":"take"}}`),
		"missing end":    json.RawMessage(`{"triggerKind":1,"selectedCompletionInfo":{"text":"take","range":{"start":{"line":2,"character":30}}}}`),
		"reversed":       json.RawMessage(`{"triggerKind":1,"selectedCompletionInfo":{"text":"take","range":{"start":{"line":2,"character":34},"end":{"line":2,"character":30}}}}`),
		"multi-line":     json.RawMessage(`{"triggerKind":1,"selectedCompletionInfo":{"text":"take","range":{"start":{"line":1,"character":0},"end":{"line":2,"character":34}}}}`),
		"past line end":  json.RawMessage(`{"triggerKind":1,"selectedCompletionInfo":{"text":"take","range":{"start":{"line":2,"character":30},"end":{"line":2,"character":90}}}}`),
		"split emoji":    json.RawMessage(`{"triggerKind":1,"selectedCompletionInfo":{"text":"take","range":{"start":{"line":2,"character":12},"end":{"line":2,"character":34}}}}`),
	} {
		t.Run(name, func(t *testing.T) {
			if context == nil {
				delete(params, "context")
			} else {
				params["context"] = context
			}
			_, err := session.Call(inlineMethod, params)
			assert.EqualValues(t, lsp.CodeInvalidParams, responseError(t, err).Code)
		})
	}
}

func TestInlineCompletionObservesCountAndEncodedResultLimits(t *testing.T) {
	source, params := cursor(t, wolfURI, "local npc = {}\nfunction npc.▮\nreturn npc")
	ask := func(limits lsp.Limits, trigger analysis.InlineCompletionTriggerKind) (json.RawMessage, error) {
		limits.DiagnosticDelay = -1
		session := start(t, newServer(t, lsp.Options{Profile: exampleProfile(t), Limits: limits}))
		_, err := session.Initialize(inlineClient(t, true))
		require.NoError(t, err)
		require.NoError(t, session.Open(wolfURI, 1, source))
		params["context"] = map[string]any{"triggerKind": trigger}
		return session.Call(inlineMethod, params)
	}
	result, err := ask(lsp.Limits{MaxCompletionItems: 1}, analysis.InlineCompletionAutomatic)
	require.NoError(t, err)
	assert.Equal(t, "[]", string(result))
	full, err := ask(lsp.Limits{}, analysis.InlineCompletionInvoked)
	require.NoError(t, err)
	var items []json.RawMessage
	require.NoError(t, json.Unmarshal(full, &items))
	require.Len(t, items, 2)
	limited, err := ask(lsp.Limits{MaxCompletionItems: 1}, analysis.InlineCompletionInvoked)
	require.NoError(t, err)
	assert.Equal(t, "["+string(items[0])+"]", string(limited))

	limitedByBytes, err := ask(lsp.Limits{MaxResultBytes: len(limited)}, analysis.InlineCompletionInvoked)
	require.NoError(t, err)
	assert.Equal(t, string(limited), string(limitedByBytes))

	_, err = ask(lsp.Limits{MaxResultBytes: len(limited) - 1}, analysis.InlineCompletionInvoked)
	failure := responseError(t, err)
	assert.EqualValues(t, lsp.CodeRequestFailed, failure.Code)
	assert.Contains(t, string(failure.Data), `"limit":"result-bytes"`)
}

func TestQueuedInlineCompletionCanBeCanceledAndCapturesContext(t *testing.T) {
	blocker := newBlocker()
	server, err := lsp.NewServerWithRequest(lsp.Options{
		Profile: exampleProfile(t), Limits: lsp.Limits{MaxWorkers: 1, DiagnosticDelay: -1},
	}, blockMethod, blocker.handle)
	require.NoError(t, err)
	session := start(t, server)
	_, err = session.Initialize(inlineClient(t, true))
	require.NoError(t, err)
	source, params := cursor(t, wolfURI, "local npc = {}\nfunction npc.▮\nreturn npc")
	require.NoError(t, session.Open(wolfURI, 1, source))
	held, err := session.Request(blockMethod, map[string]string{"name": "hold"})
	require.NoError(t, err)
	select {
	case <-blocker.started:
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}

	params["context"] = map[string]any{"triggerKind": analysis.InlineCompletionAutomatic}
	canceled, err := session.Request(inlineMethod, params)
	require.NoError(t, err)
	require.NoError(t, session.Cancel(canceled))
	_, err = canceled.Await()
	assert.EqualValues(t, lsp.CodeRequestCancelled, responseError(t, err).Code)

	old, err := session.Request(inlineMethod, params)
	require.NoError(t, err)
	var changed map[string]any
	require.NoError(t, json.Unmarshal(exampleContextJSON(t), &changed))
	changed["conditions"].(map[string]any)["kind"] = "item"
	require.NoError(t, session.SetContext(wolfURI, changed))
	close(blocker.release)
	_, err = held.Await()
	require.NoError(t, err)
	result, err := old.Await()
	require.NoError(t, err)
	assert.Equal(t, "[]", string(result), "two hooks were available at the time of the request")
	result, err = session.Call(inlineMethod, params)
	require.NoError(t, err)
	assert.Contains(t, string(result), "on_notice")
	assert.NotContains(t, string(result), "on_option_chosen")
	require.NoError(t, session.End())
	assertOneResponseEach(t, session.Received())
}

func BenchmarkInlineCompletion(b *testing.B) {
	source, err := os.ReadFile("../../cmd/luascript/testdata/latency/v1/hook.lua")
	require.NoError(b, err)
	const prefix = "bag:take(items."
	offset := strings.LastIndex(string(source), prefix+"pelt, quota)") + len(prefix+"pe")
	require.Greater(b, offset, len(prefix+"pe"))
	// Leave a partial symbol and keep the published corpus at 16 KiB.
	copy(source[offset:], source[offset+2:])
	copy(source[len(source)-2:], "  ")
	snapshot, err := analysis.NewSourceMap(source)
	require.NoError(b, err)
	position, err := snapshot.OffsetToPosition(offset)
	require.NoError(b, err)
	params := lsptest.Position(wolfURI, position.Line, position.Character)
	params["context"] = map[string]any{"triggerKind": analysis.InlineCompletionAutomatic}

	session := start(b, newServer(b, exampleOptions(b)))
	_, err = session.Initialize(inlineClient(b, true))
	require.NoError(b, err)
	require.NoError(b, session.Open(wolfURI, 1, string(source)))
	result, err := session.Call(inlineMethod, params)
	require.NoError(b, err)
	require.Contains(b, string(result), "pelt")
	b.ReportAllocs()
	for b.Loop() {
		got, err := session.Call(inlineMethod, params)
		if err != nil || string(got) != string(result) {
			b.Fatalf("got %s, %v", got, err)
		}
	}
}
