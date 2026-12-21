package lsp_test

import (
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/analysis"
	"github.com/cafecito-games/luascript/pkg/lsp"
	"github.com/cafecito-games/luascript/pkg/lsp/lsptest"
)

const (
	semanticRefresh = "workspace/semanticTokens/refresh"
	inlayRefresh    = "workspace/inlayHint/refresh"
)

func refreshClient(defaultContext json.RawMessage, semanticTokens, inlayHints bool) map[string]any {
	params := snippetClient(defaultContext)
	params["capabilities"].(map[string]any)["workspace"] = map[string]any{
		"semanticTokens": map[string]bool{"refreshSupport": semanticTokens},
		"inlayHint":      map[string]bool{"refreshSupport": inlayHints},
	}
	return params
}

func TestDocumentContextRefreshNegotiation(t *testing.T) {
	server := newServer(t, exampleOptions(t))
	initial := withoutItems(t)
	var updatedContext analysis.DocumentContext
	require.NoError(t, json.Unmarshal(exampleContextJSON(t), &updatedContext))
	updatedContext.Fields["Context.params"]["target"] = analysis.ContextField{Type: analysis.NamedType("Bag")}
	updated, err := json.Marshal(updatedContext)
	require.NoError(t, err)
	source := optionHook("ctx.params.target:take(items.pelt, 1)\nreturn pages.thanks")

	for _, testCase := range []struct {
		name  string
		token bool
		hint  bool
		want  []string
	}{
		{name: "neither"},
		{name: "tokens", token: true, want: []string{semanticRefresh}},
		{name: "hints", hint: true, want: []string{inlayRefresh}},
		{name: "both", token: true, hint: true, want: []string{semanticRefresh, inlayRefresh}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			session := start(t, server)
			_, err := session.Initialize(refreshClient(initial, testCase.token, testCase.hint))
			require.NoError(t, err)
			require.NoError(t, session.Open(wolfURI, 7, source))
			before, err := session.DiagnosticsAt(wolfURI, 7)
			require.NoError(t, err)
			assert.Contains(t, diagnosticCodes(t, before), "unknown-symbol")
			tokensBefore, hintsBefore := requestDocumentViews(t, session, source)
			assert.JSONEq(t, "[]", string(hintsBefore))

			require.NoError(t, session.SetContext(wolfURI, json.RawMessage(updated)))
			for _, method := range testCase.want {
				require.NoError(t, session.Reply(awaitRefresh(t, session, method), nil))
			}
			after, err := session.DiagnosticsAt(wolfURI, 7)
			require.NoError(t, err)
			assert.Empty(t, after.Diagnostics)
			tokensAfter, hintsAfter := requestDocumentViews(t, session, source)
			view := diagnose(t, updated, source).View
			assert.NotEqual(t, tokensBefore, tokensAfter)
			assert.JSONEq(t, encode(t, view.SemanticTokens()), string(tokensAfter))
			hints, err := view.InlayHints(analysis.Span{Start: 0, End: len(source)})
			require.NoError(t, err)
			require.Len(t, hints, 2)
			assert.JSONEq(t, encode(t, hints), string(hintsAfter))

			// An identical push, a rejected replacement and an unopened URI
			// produce no refresh, even after both slots have been released.
			require.NoError(t, session.SetContext(wolfURI, updatedContext))
			require.NoError(t, session.SetContext(wolfURI, json.RawMessage(`{"schema_version":0}`)))
			require.NoError(t, session.SetContext(bearURI, updatedContext))
			for _, expected := range []string{"invalid", "is not open"} {
				shown, err := session.Await("window/showMessage", nil)
				require.NoError(t, err)
				assert.Contains(t, string(shown), expected)
			}
			tokens, hintsResult := requestDocumentViews(t, session, source)
			assert.Equal(t, tokensAfter, tokens)
			assert.Equal(t, hintsAfter, hintsResult)
			require.NoError(t, session.End())

			var methods []string
			for _, message := range session.Received() {
				if message.IsRequest() {
					methods = append(methods, message.Method)
				}
			}
			assert.Equal(t, testCase.want, methods)
			assert.Len(t, publications(t, session.Received(), wolfURI), 2)
		})
	}
}

func requestDocumentViews(t *testing.T, session *lsptest.Session, source string) (tokens, hints json.RawMessage) {
	t.Helper()
	tokens, err := session.Call("textDocument/semanticTokens/full", document(wolfURI))
	require.NoError(t, err)
	hints, err = session.Call("textDocument/inlayHint", with(document(wolfURI), wholeRange(t, source)))
	require.NoError(t, err)
	return tokens, hints
}

func awaitRefresh(t *testing.T, session *lsptest.Session, method string) lsptest.Message {
	t.Helper()
	request, err := session.AwaitMessage(method, func(message lsptest.Message) bool {
		return message.IsRequest() && message.Method == method
	})
	require.NoError(t, err)
	require.Nil(t, request.Params)
	var id string
	require.NoError(t, json.Unmarshal(request.ID, &id))
	require.NotEmpty(t, id)
	return request
}

func countRefreshes(session *lsptest.Session, method string) int {
	count := 0
	for _, message := range session.Received() {
		if message.Method == method && message.IsRequest() {
			count++
		}
	}
	return count
}

func TestWorkspaceRefreshCoalescesAcrossDocumentsWithinOneSession(t *testing.T) {
	server := newServer(t, exampleOptions(t))
	initial, updated := withoutItems(t), exampleContextJSON(t)
	first, second := start(t, server), start(t, server)
	_, err := first.Initialize(refreshClient(initial, true, true))
	require.NoError(t, err)
	_, err = second.Initialize(refreshClient(initial, false, true))
	require.NoError(t, err)
	source := optionHook(takePelt)
	require.NoError(t, first.Open(wolfURI, 1, source))
	require.NoError(t, first.Open(bearURI, 3, source))
	require.NoError(t, second.Open(wolfURI, 2, source))
	require.NoError(t, first.SetContext(wolfURI, updated))
	tokens := awaitRefresh(t, first, semanticRefresh)
	hints := awaitRefresh(t, first, inlayRefresh)

	// Two documents change while both workspace requests are unanswered.
	push := func(uri string, contexts ...json.RawMessage) {
		for range 8 {
			for _, next := range contexts {
				assert.NoError(t, first.SetContext(uri, next))
			}
		}
	}
	var pushes sync.WaitGroup
	pushes.Go(func() { push(wolfURI, initial, updated) })
	pushes.Go(func() { push(bearURI, updated, initial) })
	pushes.Wait()

	require.NoError(t, second.SetContext(wolfURI, updated))
	other := awaitRefresh(t, second, inlayRefresh)
	assert.Equal(t, tokens.ID, other.ID, "request IDs are local to each session")
	require.NoError(t, second.Reply(other, nil))
	require.NoError(t, second.SetContext(wolfURI, initial))
	require.NoError(t, second.Reply(awaitRefresh(t, second, inlayRefresh), nil))
	settled(t, first)
	assert.Equal(t, 1, countRefreshes(first, semanticRefresh))
	assert.Equal(t, 1, countRefreshes(first, inlayRefresh))
	settled(t, second)
	assert.Zero(t, countRefreshes(second, semanticRefresh))

	for uri, contextJSON := range map[string]json.RawMessage{wolfURI: updated, bearURI: initial} {
		result, err := first.Call("textDocument/semanticTokens/full", document(uri))
		require.NoError(t, err)
		assert.JSONEq(t, encode(t, diagnose(t, contextJSON, source).View.SemanticTokens()), string(result))
	}
	result, err := second.Call("textDocument/semanticTokens/full", document(wolfURI))
	require.NoError(t, err)
	assert.JSONEq(t, encode(t, diagnose(t, initial, source).View.SemanticTokens()), string(result))

	require.NoError(t, first.Reply(tokens, nil))
	nextTokens := awaitRefresh(t, first, semanticRefresh)
	assert.NotEqual(t, tokens.ID, nextTokens.ID)
	require.NoError(t, first.Reply(tokens, nil)) // late duplicate
	require.NoError(t, first.Reply(hints, nil))
	nextHints := awaitRefresh(t, first, inlayRefresh)
	assert.NotEqual(t, hints.ID, nextHints.ID)
	require.NoError(t, first.Reply(nextTokens, nil))
	require.NoError(t, first.Reply(nextHints, nil))
	require.NoError(t, first.End())
	require.NoError(t, second.End())
	assert.Equal(t, 2, countRefreshes(first, semanticRefresh))
	assert.Equal(t, 2, countRefreshes(first, inlayRefresh))
	assert.Equal(t, 2, countRefreshes(second, inlayRefresh))
}

func TestMalformedRefreshRepliesLeaveTheRequestOutstanding(t *testing.T) {
	session := start(t, newServer(t, exampleOptions(t)))
	initial, updated := withoutItems(t), exampleContextJSON(t)
	_, err := session.Initialize(refreshClient(initial, true, false))
	require.NoError(t, err)
	require.NoError(t, session.Open(wolfURI, 1, optionHook(takePelt)))
	require.NoError(t, session.SetContext(wolfURI, updated))
	request := awaitRefresh(t, session, semanticRefresh)
	require.NoError(t, session.SetContext(wolfURI, initial))

	for _, fields := range []string{
		`"result":false`,
		`"result":null,"error":{"code":-32601,"message":"no"}`,
		`"result":null,"error":null`,
		`"result":false,"result":null`,
		`"result":null,"method":"shutdown"`,
		`"result":null,"params":null`,
		fmt.Sprintf(`"result":null,"id":%s`, request.ID),
		`"result":null,"jsonrpc":"1.0","jsonrpc":"2.0"`,
		`"error":null`,
		`"error":{"code":null,"message":"no"}`,
		`"error":{"code":-32601,"message":null}`,
		`"error":{"code":-32601}`,
		`"error":{"message":"no"}`,
		`"error":{"code":-32601.5,"message":"no"}`,
		`"error":{"code":"-32601","message":"no"}`,
		`"error":{"code":-32601,"code":0,"message":"no"}`,
	} {
		require.NoError(t, session.WriteMessage(fmt.Appendf(nil, `{"jsonrpc":"2.0","id":%s,%s}`, request.ID, fields)))
		settled(t, session)
		assert.Equal(t, 1, countRefreshes(session, semanticRefresh), "%s completed the refresh", fields)
	}
	for _, envelope := range []string{
		`{"jsonrpc":"2.0","id":404,"result":null}`,
		`{"jsonrpc":"2.0","id":"wrong","result":null}`,
		`{"jsonrpc":"2.0","id":null,"result":null}`,
		`{"jsonrpc":"2.0","result":null}`,
		fmt.Sprintf(`{"jsonrpc":"1.0","id":%s,"result":null}`, request.ID),
	} {
		require.NoError(t, session.WriteMessage([]byte(envelope)))
	}
	settled(t, session)
	assert.Equal(t, 1, countRefreshes(session, semanticRefresh))

	// A refusal releases the slot and delivers one refresh for the burst.
	refused := fmt.Appendf(nil, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"declined"}}`, request.ID)
	require.NoError(t, session.WriteMessage(refused))
	trailing := awaitRefresh(t, session, semanticRefresh)
	assert.NotEqual(t, request.ID, trailing.ID)
	require.NoError(t, session.SetContext(wolfURI, updated))
	require.NoError(t, session.WriteMessage(refused))
	settled(t, session)
	assert.Equal(t, 2, countRefreshes(session, semanticRefresh), "the old reply cannot release the trailing request")

	require.NoError(t, session.Reply(trailing, nil))
	latest := awaitRefresh(t, session, semanticRefresh)
	require.NoError(t, session.WriteMessage(fmt.Appendf(nil, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"declined"}}`, latest.ID)))
	require.NoError(t, session.End())
	assert.Equal(t, 3, countRefreshes(session, semanticRefresh), "a refusal cannot cause a retry")
}

func TestUnansweredRefreshesDoNotBlockDiagnosticsCancellationOrShutdown(t *testing.T) {
	blocker := newBlocker()
	server, err := lsp.NewServerWithRequest(exampleOptions(t), blockMethod, blocker.handle)
	require.NoError(t, err)
	session := start(t, server)
	initial, updated := withoutItems(t), exampleContextJSON(t)
	_, err = session.Initialize(refreshClient(initial, true, true))
	require.NoError(t, err)
	require.NoError(t, session.Open(wolfURI, 5, optionHook(takePelt)))
	published, err := session.DiagnosticsAt(wolfURI, 5)
	require.NoError(t, err)
	assert.Contains(t, diagnosticCodes(t, published), "unknown-symbol")

	require.NoError(t, session.SetContext(wolfURI, updated))
	tokens := awaitRefresh(t, session, semanticRefresh)
	awaitRefresh(t, session, inlayRefresh)
	published, err = session.DiagnosticsAt(wolfURI, 5)
	require.NoError(t, err)
	assert.Empty(t, published.Diagnostics)

	// A request and cancellation sharing the server's ID operate on the
	// client request only. The unanswered refresh remains outstanding.
	require.NoError(t, session.WriteMessage(fmt.Appendf(nil, `{"jsonrpc":"2.0","id":%s,"method":%q}`, tokens.ID, blockMethod)))
	select {
	case <-blocker.started:
	case <-time.After(lsptest.DefaultTimeout):
		t.Fatal("client request did not start")
	}
	require.NoError(t, session.Notify("$/cancelRequest", map[string]json.RawMessage{"id": tokens.ID}))
	response, err := session.AwaitMessage("the canceled client request", func(message lsptest.Message) bool {
		return message.IsResponse() && string(message.ID) == string(tokens.ID)
	})
	require.NoError(t, err)
	require.NotNil(t, response.Error)
	assert.Equal(t, int(lsp.CodeRequestCancelled), response.Error.Code)
	require.NoError(t, session.SetContext(wolfURI, initial))
	published, err = session.DiagnosticsAt(wolfURI, 5)
	require.NoError(t, err)
	assert.Contains(t, diagnosticCodes(t, published), "unknown-symbol")

	_, err = session.Call("shutdown", nil)
	require.NoError(t, err)
	require.NoError(t, session.Reply(tokens, nil)) // arrives after shutdown
	require.NoError(t, session.Notify("exit", nil))
	require.NoError(t, session.Served())
	assert.Equal(t, 1, countRefreshes(session, semanticRefresh))
	assert.Equal(t, 1, countRefreshes(session, inlayRefresh))
}
