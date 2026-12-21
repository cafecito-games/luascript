package lsp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/analysis"
	"github.com/cafecito-games/luascript/pkg/lsp"
	"github.com/cafecito-games/luascript/pkg/lsp/lsptest"
)

func TestInitializeReportsBuildIdentityAndCapabilities(t *testing.T) {
	options := exampleOptions(t)
	options.Name, options.Version, options.Commit = "scriptsim", "1.4.0", "0123abc"
	session := start(t, newServer(t, options))

	result, err := session.Initialize(nil)
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"capabilities": {
			"positionEncoding": "utf-16",
			"textDocumentSync": {"openClose": true, "change": 1},
			"completionProvider": {"triggerCharacters": [".", ":", "\"", "'"]},
			"hoverProvider": true,
			"signatureHelpProvider": {"triggerCharacters": ["(", ","]},
			"codeActionProvider": true,
			"semanticTokensProvider": {
				"legend": {
					"tokenTypes": ["comment", "keyword", "string", "number", "operator", "variable", "parameter",
						"function", "method", "property", "namespace",
						"entryFunction", "hostMember", "symbolSet", "symbol", "unknownSymbol"],
					"tokenModifiers": ["declaration", "readonly", "defaultLibrary"]
				},
				"full": true
			},
			"documentSymbolProvider": true,
			"callHierarchyProvider": true,
			"definitionProvider": true,
			"referencesProvider": true,
			"documentHighlightProvider": true,
			"renameProvider": true,
			"foldingRangeProvider": true,
			"selectionRangeProvider": true,
			"inlayHintProvider": true,
			"documentFormattingProvider": true,
			"documentRangeFormattingProvider": true,
			"documentOnTypeFormattingProvider": {"firstTriggerCharacter": "\n"},
			"experimental": {"luascript": {
				"commit": "0123abc", "profileVersions": [1], "contextVersions": [1],
				"symbolReferencesProvider": true, "symbolAtPositionProvider": true
			}}
		},
		"serverInfo": {"name": "scriptsim", "version": "1.4.0"}
	}`, string(result))
	require.NoError(t, session.End())
}

func TestInitializeDefaultsTheServerName(t *testing.T) {
	session := start(t, newServer(t, lsp.Options{}))
	result, err := session.Initialize(nil)
	require.NoError(t, err)
	var decoded struct {
		ServerInfo   map[string]any `json:"serverInfo"`
		Capabilities struct {
			Experimental struct {
				LuaScript lsp.ExperimentalCapabilities `json:"luascript"`
			} `json:"experimental"`
		} `json:"capabilities"`
	}
	require.NoError(t, json.Unmarshal(result, &decoded))
	assert.Equal(t, map[string]any{"name": lsp.DefaultServerName}, decoded.ServerInfo)
	assert.Equal(t, lsp.ExperimentalCapabilities{
		ProfileVersions: analysis.SupportedProfileVersions(),
		ContextVersions: analysis.SupportedDocumentContextVersions(),

		SymbolReferencesProvider: true,
		SymbolAtPositionProvider: true,
	}, decoded.Capabilities.Experimental.LuaScript)
}

func TestLifecycleGatesEveryRequest(t *testing.T) {
	session := start(t, newServer(t, exampleOptions(t)))

	_, err := session.Call("textDocument/hover", lsptest.Position(wolfURI, 0, 0))
	assert.Equal(t, int(lsp.CodeServerNotInitialized), responseError(t, err).Code)
	// A notification before initialize is dropped, so nothing is open after it.
	require.NoError(t, session.Open(wolfURI, 1, "return 1"))

	_, err = session.Initialize(nil)
	require.NoError(t, err)
	_, err = session.Call("textDocument/hover", lsptest.Position(wolfURI, 0, 0))
	failure := responseError(t, err)
	assert.Equal(t, int(lsp.CodeInvalidParams), failure.Code)
	assert.Contains(t, failure.Message, "is not open")

	_, err = session.Call("initialize", map[string]any{"capabilities": map[string]any{}})
	assert.Equal(t, int(lsp.CodeInvalidRequest), responseError(t, err).Code)

	_, err = session.Call("workspace/symbol", map[string]any{"query": ""})
	assert.Equal(t, int(lsp.CodeMethodNotFound), responseError(t, err).Code)

	result, err := session.Call("shutdown", nil)
	require.NoError(t, err)
	assert.Equal(t, "null", string(result))

	_, err = session.Call("textDocument/hover", lsptest.Position(wolfURI, 0, 0))
	assert.Equal(t, int(lsp.CodeInvalidRequest), responseError(t, err).Code)
	// Notifications after shutdown are dropped: this would otherwise publish.
	require.NoError(t, session.Open(bearURI, 1, "return 1"))

	require.NoError(t, session.Notify("exit", nil))
	require.NoError(t, session.Served())
	assert.Empty(t, publications(t, session.Received(), wolfURI))
	assert.Empty(t, publications(t, session.Received(), bearURI))
}

func TestExitBeforeShutdownIsAnAbnormalEnd(t *testing.T) {
	session := start(t, newServer(t, exampleOptions(t)))
	_, err := session.Initialize(nil)
	require.NoError(t, err)
	require.NoError(t, session.Notify("exit", nil))
	require.ErrorIs(t, session.Served(), lsp.ErrExitBeforeShutdown)

	uninitialized := start(t, newServer(t, exampleOptions(t)))
	require.NoError(t, uninitialized.Notify("exit", nil))
	assert.ErrorIs(t, uninitialized.Served(), lsp.ErrExitBeforeShutdown)
}

func TestInitializeFailsOnAnInvalidProfileAndServesNothing(t *testing.T) {
	_, profileError := analysis.LoadProfile([]byte(`{"schema_version": 1, "compile": {"reserved_global": false}, "globals": {"items": {"type": {"set": "items"}}}}`))
	var invalid *analysis.ValidationError
	require.ErrorAs(t, profileError, &invalid)

	var log bytes.Buffer
	session := start(t, newServer(t, lsp.Options{ProfileError: profileError, Limits: immediate(), Log: &log}))
	for range 2 {
		_, err := session.Initialize(nil)
		failure := responseError(t, err)
		assert.Equal(t, int(lsp.CodeInvalidParams), failure.Code)
		assert.Contains(t, failure.Message, invalid.Path)
		assert.Contains(t, failure.Message, "supported profile versions: [1]")
		var data lsp.ContractErrorData
		require.NoError(t, json.Unmarshal(failure.Data, &data))
		assert.Equal(t, lsp.ContractErrorData{
			Document: "profile", Path: invalid.Path, Reason: invalid.Reason,
			ProfileVersions: []int{1}, ContextVersions: []int{1},
		}, data)
	}

	// The session never falls back to a broader profile: it stays
	// uninitialized, so it opens nothing and answers nothing.
	require.NoError(t, session.Open(wolfURI, 1, "return math.pi"))
	_, err := session.Call("textDocument/completion", lsptest.Position(wolfURI, 0, 7))
	assert.Equal(t, int(lsp.CodeServerNotInitialized), responseError(t, err).Code)
	require.NoError(t, session.End())
	assert.Empty(t, publications(t, session.Received(), wolfURI))
	assert.Contains(t, log.String(), "initialize failed")
}

func TestInitializeReportsAnUnsupportedProfileVersion(t *testing.T) {
	_, profileError := analysis.LoadProfile([]byte(`{"schema_version": 2, "compile": {"reserved_global": false}}`))
	require.Error(t, profileError)
	session := start(t, newServer(t, lsp.Options{ProfileError: profileError}))
	_, err := session.Initialize(nil)
	var data lsp.ContractErrorData
	require.NoError(t, json.Unmarshal(responseError(t, err).Data, &data))
	assert.Equal(t, "$.schema_version", data.Path)
	assert.Equal(t, []int{1}, data.ProfileVersions)
}

func TestInitializeReportsAProfileThatCouldNotBeRead(t *testing.T) {
	session := start(t, newServer(t, lsp.Options{ProfileError: errors.New("open profile.json: no such file")}))
	_, err := session.Initialize(nil)
	failure := responseError(t, err)
	assert.Equal(t, int(lsp.CodeInvalidParams), failure.Code)
	var data lsp.ContractErrorData
	require.NoError(t, json.Unmarshal(failure.Data, &data))
	assert.Equal(t, lsp.ContractErrorData{
		Document: "profile", Reason: "open profile.json: no such file",
		ProfileVersions: []int{1}, ContextVersions: []int{1},
	}, data)
}

func TestInitializeFailsOnAnInvalidDefaultContext(t *testing.T) {
	session := start(t, newServer(t, exampleOptions(t)))
	_, err := session.Initialize(map[string]any{
		"capabilities":          map[string]any{},
		"initializationOptions": map[string]any{"defaultContext": json.RawMessage(`{"schema_version": 1, "symbols": {"weapons": []}}`)},
	})
	failure := responseError(t, err)
	assert.Equal(t, int(lsp.CodeInvalidParams), failure.Code)
	var data lsp.ContractErrorData
	require.NoError(t, json.Unmarshal(failure.Data, &data))
	assert.Equal(t, "context", data.Document)
	assert.Equal(t, "$.symbols.weapons", data.Path)
	assert.NotEmpty(t, data.Reason)
	assert.Equal(t, []int{1}, data.ContextVersions)

	_, err = session.Call("textDocument/hover", lsptest.Position(wolfURI, 0, 0))
	assert.Equal(t, int(lsp.CodeServerNotInitialized), responseError(t, err).Code)

	// The same client can initialize again with a context that is valid.
	_, err = session.Initialize(snippetClient(exampleContextJSON(t)))
	require.NoError(t, err)
}

func TestInitializeRejectsMistypedParams(t *testing.T) {
	session := start(t, newServer(t, exampleOptions(t)))
	for _, params := range []any{nil, []any{}, map[string]any{"capabilities": "all"}} {
		pending, err := session.Request("initialize", params)
		require.NoError(t, err)
		_, err = pending.Await()
		assert.Equal(t, int(lsp.CodeInvalidParams), responseError(t, err).Code, "%v", params)
	}
}

func TestNewServerRejectsContradictoryOptions(t *testing.T) {
	_, err := lsp.NewServer(lsp.Options{Profile: exampleProfile(t), ProfileError: errors.New("unreadable")})
	require.ErrorContains(t, err, "mutually exclusive")

	_, err = lsp.NewServer(lsp.Options{Limits: lsp.Limits{MaxWorkers: -1}})
	require.ErrorContains(t, err, "MaxWorkers")
	_, err = lsp.NewServer(lsp.Options{Limits: lsp.Limits{MaxCompletionItems: analysis.MaxCompletionItems + 1}})
	require.ErrorContains(t, err, "MaxCompletionItems")
	_, err = lsp.NewServer(lsp.Options{Limits: lsp.Limits{Semantic: analysis.SemanticOptions{MaxSteps: -1}}})
	require.ErrorContains(t, err, "Semantic.MaxSteps")
}

func TestServeRejectsMissingStreams(t *testing.T) {
	server := newServer(t, lsp.Options{})
	require.Error(t, server.Serve(context.Background(), nil, io.Discard))
	require.Error(t, server.Serve(context.Background(), strings.NewReader(""), nil))
}

func TestServeStopsOnEndOfInputAndFinishesAcceptedWork(t *testing.T) {
	source, position := cursor(t, wolfURI, optionHook("ctx.player.▮"))
	transcript, err := lsptest.Transcript(
		lsptest.RequestMessage(1, "initialize", snippetClient(exampleContextJSON(t))),
		lsptest.NotificationMessage("initialized", map[string]any{}),
		lsptest.NotificationMessage("textDocument/didOpen", map[string]any{
			"textDocument": map[string]any{"uri": wolfURI, "version": 1, "text": source},
		}),
		lsptest.RequestMessage(2, "textDocument/completion", position),
		lsptest.RequestMessage(3, "textDocument/hover", position),
	)
	require.NoError(t, err)

	// A long delay proves that the end of input publishes what is pending
	// rather than waiting for it or dropping it.
	options := exampleOptions(t)
	options.Limits.DiagnosticDelay = 1 << 40
	var output bytes.Buffer
	require.NoError(t, newServer(t, options).Serve(context.Background(), bytes.NewReader(transcript), &output))

	messages, err := lsptest.ReadMessages(&output)
	require.NoError(t, err)
	require.Len(t, messages, 4)
	answered := map[string]bool{}
	for _, message := range messages {
		if message.IsResponse() {
			require.Nil(t, message.Error)
			answered[string(message.ID)] = true
		}
	}
	assert.Equal(t, map[string]bool{"1": true, "2": true, "3": true}, answered)
	published := publications(t, messages, wolfURI)
	require.Len(t, published, 1)
	assert.Equal(t, []string{"compile-error"}, diagnosticCodes(t, published[0]))
}

func TestServeReturnsTheContextErrorWhenCanceled(t *testing.T) {
	session := start(t, newServer(t, exampleOptions(t)))
	_, err := session.Initialize(nil)
	require.NoError(t, err)
	assert.ErrorIs(t, session.Abort(), context.Canceled)
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("the pipe is broken") }

func TestServeReturnsAWriteFailure(t *testing.T) {
	transcript, err := lsptest.Transcript(lsptest.RequestMessage(1, "initialize", map[string]any{"capabilities": map[string]any{}}))
	require.NoError(t, err)
	input, feed := io.Pipe()
	defer func() { _ = feed.Close() }()
	go func() { _, _ = feed.Write(transcript) }()
	err = newServer(t, lsp.Options{}).Serve(context.Background(), input, failingWriter{})
	require.ErrorContains(t, err, "the pipe is broken")
}

func TestASessionRestartsFromNothing(t *testing.T) {
	server := newServer(t, exampleOptions(t))
	source := optionHook("ctx.player.bag:take(items.pelt, 1)\nreturn pages.thanks")

	first := start(t, server)
	_, err := first.Initialize(snippetClient(exampleContextJSON(t)))
	require.NoError(t, err)
	require.NoError(t, first.Open(wolfURI, 7, source))
	require.NoError(t, first.SetContext(wolfURI, withoutItems(t)))
	require.NoError(t, first.End())
	before := publications(t, first.Received(), wolfURI)
	require.NotEmpty(t, before)
	assert.Equal(t, []string{"unknown-symbol"}, diagnosticCodes(t, before[len(before)-1]))

	// The second session of the same server knows nothing of the first: the
	// document is not open, and the default context applies until the
	// client replays its open and its push.
	second := start(t, server)
	_, err = second.Initialize(snippetClient(exampleContextJSON(t)))
	require.NoError(t, err)
	_, err = second.Call("textDocument/hover", lsptest.Position(wolfURI, 0, 0))
	assert.Contains(t, responseError(t, err).Message, "is not open")

	require.NoError(t, second.Open(wolfURI, 1, source))
	published, err := second.DiagnosticsAt(wolfURI, 1)
	require.NoError(t, err)
	assert.Empty(t, published.Diagnostics)
	require.NoError(t, second.SetContext(wolfURI, withoutItems(t)))
	published, err = second.DiagnosticsAt(wolfURI, 1)
	require.NoError(t, err)
	assert.Equal(t, before[len(before)-1].Diagnostics, published.Diagnostics)
	require.NoError(t, second.End())
}

func TestServeCanAbandonAcceptedWorkAfterEOF(t *testing.T) {
	for _, failure := range []string{"cancel", "write failure"} {
		t.Run(failure, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				blocked := newBlocker()
				options := lsp.Options{Limits: lsp.Limits{MaxWorkers: 1}}
				server, err := lsp.NewServerWithRequest(options, blockMethod, blocked.handle)
				require.NoError(t, err)
				transcript, err := lsptest.Transcript(
					lsptest.RequestMessage(1, "initialize", map[string]any{}),
					lsptest.RequestMessage(2, blockMethod, map[string]int{"index": 1}),
					lsptest.RequestMessage(3, blockMethod, map[string]int{"index": 2}),
				)
				require.NoError(t, err)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				reader, writer := io.Pipe()
				defer func() { _ = reader.Close() }()
				served := make(chan error, 1)
				go func() {
					served <- server.Serve(ctx, bytes.NewReader(transcript), writer)
				}()

				// Input has reached EOF. The writer is blocked on initialize
				// and Serve is waiting for the running request to return.
				synctest.Wait()
				require.EqualValues(t, 1, blocked.running.Load())
				if failure == "cancel" {
					cancel()
				} else {
					require.NoError(t, reader.CloseWithError(errors.New("the pipe is broken")))
				}
				synctest.Wait()
				close(blocked.release)
				assert.EqualValues(t, 1, blocked.canceled.Load())
				assert.Len(t, blocked.started, 1, "the queued request must not start")
				if failure == "cancel" {
					require.ErrorIs(t, <-served, context.Canceled)
				} else {
					require.ErrorContains(t, <-served, "the pipe is broken")
				}
			})
		})
	}
}
