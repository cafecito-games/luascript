package lsp_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/analysis"
	"github.com/cafecito-games/luascript/pkg/lsp"
	"github.com/cafecito-games/luascript/pkg/lsp/lsptest"
)

const blockMethod = "test/block"

// blocker is a request that occupies a worker until it is released or
// canceled.
type blocker struct {
	started  chan string
	release  chan struct{}
	running  atomic.Int32
	mostSeen atomic.Int32
	canceled atomic.Int32
}

func newBlocker() *blocker {
	return &blocker{started: make(chan string, 64), release: make(chan struct{})}
}

func (blocker *blocker) handle(ctx context.Context, params json.RawMessage) (any, error) {
	running := blocker.running.Add(1)
	defer blocker.running.Add(-1)
	for {
		seen := blocker.mostSeen.Load()
		if running <= seen || blocker.mostSeen.CompareAndSwap(seen, running) {
			break
		}
	}
	blocker.started <- string(params)
	select {
	case <-blocker.release:
		return json.RawMessage(params), nil
	case <-ctx.Done():
		blocker.canceled.Add(1)
		return nil, ctx.Err()
	}
}

func startBlocking(t *testing.T, limits lsp.Limits) (*lsptest.Session, *blocker) {
	t.Helper()
	blocker := newBlocker()
	limits.DiagnosticDelay = -1
	server, err := lsp.NewServerWithRequest(lsp.Options{Profile: exampleProfile(t), Limits: limits}, blockMethod, blocker.handle)
	require.NoError(t, err)
	session := start(t, server)
	_, err = session.Initialize(snippetClient(exampleContextJSON(t)))
	require.NoError(t, err)
	return session, blocker
}

func TestRequestsBeyondTheQueueAreRefusedAtOnce(t *testing.T) {
	session, blocker := startBlocking(t, lsp.Limits{MaxWorkers: 2, MaxQueuedRequests: 3})

	var accepted []*lsptest.Pending
	for index := range 5 {
		pending, err := session.Request(blockMethod, map[string]int{"index": index})
		require.NoError(t, err)
		accepted = append(accepted, pending)
		if index < 2 {
			<-blocker.started
		}
	}
	// Two requests run and three wait: the queue is full.
	for range 2 {
		_, err := session.Call(blockMethod, map[string]int{"index": -1})
		failure := responseError(t, err)
		assert.Equal(t, int(lsp.CodeRequestFailed), failure.Code)
		assert.Contains(t, failure.Message, "overloaded")
		assert.JSONEq(t, `{"limit": "queued-requests", "maximum": 3}`, string(failure.Data))
	}
	// Input keeps being handled while every worker is busy.
	require.NoError(t, session.Open(wolfURI, 1, "return ("))
	published, err := session.DiagnosticsAt(wolfURI, 1)
	require.NoError(t, err)
	assert.Equal(t, []string{"compile-error"}, diagnosticCodes(t, published))

	close(blocker.release)
	for index, pending := range accepted {
		result, err := pending.Await()
		require.NoError(t, err)
		assert.JSONEq(t, fmt.Sprintf(`{"index": %d}`, index), string(result))
	}
	assert.EqualValues(t, 2, blocker.mostSeen.Load(), "no more than MaxWorkers requests ever ran at once")

	// With the queue drained the server accepts requests again.
	_, err = session.Call(blockMethod, map[string]int{"index": 9})
	require.NoError(t, err)
	require.NoError(t, session.End())
}

func TestACanceledWaitingRequestFreesItsPlaceWhileAnotherRuns(t *testing.T) {
	session, blocker := startBlocking(t, lsp.Limits{MaxWorkers: 1, MaxQueuedRequests: 1})
	source, position := cursor(t, wolfURI, optionHook("ctx.player.▮"))
	require.NoError(t, session.Open(wolfURI, 1, source))

	running, err := session.Request(blockMethod, map[string]string{"name": "running"})
	require.NoError(t, err)
	<-blocker.started
	waiting, err := session.Request("textDocument/completion", position)
	require.NoError(t, err)

	require.NoError(t, session.Cancel(waiting))
	_, err = waiting.Await()
	failure := responseError(t, err)
	assert.Equal(t, int(lsp.CodeRequestCancelled), failure.Code)

	// The canceled request gave its place back, so the next one is queued
	// rather than refused, and the running request never noticed.
	next, err := session.Request("textDocument/completion", position)
	require.NoError(t, err)
	settled(t, session)
	assert.Zero(t, blocker.canceled.Load())
	close(blocker.release)
	result, err := running.Await()
	require.NoError(t, err)
	assert.JSONEq(t, `{"name": "running"}`, string(result))
	result, err = next.Await()
	require.NoError(t, err)
	assert.Contains(t, completionLabels(t, result), "bag")

	require.NoError(t, session.End())
	assertOneResponseEach(t, session.Received())
}

func TestACanceledRunningRequestAnswersCanceledOnce(t *testing.T) {
	session, blocker := startBlocking(t, lsp.Limits{MaxWorkers: 2})
	running, err := session.Request(blockMethod, map[string]string{"name": "canceled"})
	require.NoError(t, err)
	<-blocker.started
	other, err := session.Request(blockMethod, map[string]string{"name": "other"})
	require.NoError(t, err)
	<-blocker.started

	require.NoError(t, session.Cancel(running))
	// Cancellation is by id: unknown, answered and malformed ids are ignored.
	require.NoError(t, session.Notify("$/cancelRequest", map[string]any{"id": 999}))
	require.NoError(t, session.Notify("$/cancelRequest", map[string]any{"id": []int{1}}))
	require.NoError(t, session.Notify("$/cancelRequest", map[string]any{}))
	_, err = running.Await()
	assert.Equal(t, int(lsp.CodeRequestCancelled), responseError(t, err).Code)

	close(blocker.release)
	result, err := other.Await()
	require.NoError(t, err)
	assert.JSONEq(t, `{"name": "other"}`, string(result))
	// Canceling a request that was already answered does nothing.
	require.NoError(t, session.Cancel(other))
	require.NoError(t, session.End())
	assert.EqualValues(t, 1, blocker.canceled.Load(), "the task of the canceled request saw its context end")
	assertOneResponseEach(t, session.Received())
}

func assertOneResponseEach(t *testing.T, messages []lsptest.Message) {
	t.Helper()
	seen := map[string]int{}
	for _, message := range messages {
		if message.IsResponse() {
			seen[string(message.ID)]++
		}
	}
	for id, count := range seen {
		assert.Equal(t, 1, count, "request %s", id)
	}
}

func TestARequestIDInFlightCannotBeReused(t *testing.T) {
	session, blocker := startBlocking(t, lsp.Limits{MaxWorkers: 1})
	request := func(id int) []byte {
		return fmt.Appendf(nil, `{"jsonrpc":"2.0","id":%d,"method":%q,"params":{}}`, id, blockMethod)
	}
	require.NoError(t, session.WriteMessage(request(700)))
	<-blocker.started
	require.NoError(t, session.WriteMessage(request(700)))
	duplicate, err := session.AwaitMessage("the refusal", func(message lsptest.Message) bool { return message.Error != nil })
	require.NoError(t, err)
	assert.Equal(t, "700", string(duplicate.ID))
	assert.Equal(t, int(lsp.CodeInvalidRequest), duplicate.Error.Code)
	close(blocker.release)
	_, err = session.AwaitMessage("the answer", func(message lsptest.Message) bool { return message.Result != nil })
	require.NoError(t, err)
}

func TestAPanicFailsOnlyItsRequest(t *testing.T) {
	var log strings.Builder
	server, err := lsp.NewServerWithRequest(lsp.Options{Limits: immediate(), Log: &log}, "test/fail", func(_ context.Context, params json.RawMessage) (any, error) {
		switch string(params) {
		case `{"how":"panic"}`:
			panic("boom")
		case `{"how":"error"}`:
			return nil, errors.New("no luck")
		case `{"how":"unencodable"}`:
			return func() {}, nil
		case `{"how":"refuse"}`:
			return nil, &lsp.ResponseError{Code: lsp.CodeInvalidParams, Message: "refused"}
		}
		return "fine", nil
	})
	require.NoError(t, err)
	session := start(t, server)
	_, err = session.Initialize(nil)
	require.NoError(t, err)

	for how, code := range map[string]lsp.ErrorCode{
		"panic": lsp.CodeInternalError, "error": lsp.CodeInternalError,
		"unencodable": lsp.CodeInternalError, "refuse": lsp.CodeInvalidParams,
	} {
		_, err = session.Call("test/fail", map[string]string{"how": how})
		assert.Equal(t, int(code), responseError(t, err).Code, how)
	}
	result, err := session.Call("test/fail", map[string]string{"how": "work"})
	require.NoError(t, err)
	assert.Equal(t, `"fine"`, string(result))
	require.NoError(t, session.End())
	assert.Contains(t, log.String(), `recovered a panic answering "test/fail": boom`)
}

func TestAnOversizeMessageIsSkippedAndTheSessionContinues(t *testing.T) {
	limits := immediate()
	limits.MaxMessageBytes = 512
	session := start(t, newServer(t, lsp.Options{Profile: exampleProfile(t), Limits: limits}))
	_, err := session.Initialize(nil)
	require.NoError(t, err)

	exact := `{"jsonrpc":"2.0","method":"textDocument/didOpen","params":{"textDocument":{"uri":"` + wolfURI + `","version":1,"text":"return (`
	exact += strings.Repeat(" ", 512-len(exact)-4) + `"}}}`
	require.Len(t, exact, 512)
	require.NoError(t, session.WriteMessage([]byte(exact)))
	published, err := session.DiagnosticsAt(wolfURI, 1)
	require.NoError(t, err, "a message of exactly the limit is accepted")
	assert.Equal(t, []string{"compile-error"}, diagnosticCodes(t, published))

	over := strings.Replace(exact, "return (", "return ( ", 1)
	require.Len(t, over, 513)
	require.NoError(t, session.WriteMessage([]byte(over)))
	refusal, err := session.AwaitMessage("the refusal", func(message lsptest.Message) bool { return message.IsResponse() })
	require.NoError(t, err)
	assert.Equal(t, "null", string(refusal.ID))
	assert.Equal(t, int(lsp.CodeInvalidRequest), refusal.Error.Code)
	assert.Contains(t, refusal.Error.Message, "513 bytes, over the limit of 512 bytes")

	// The stream is still in sync and the document untouched.
	require.NoError(t, session.Change(wolfURI, 2, "return 1"))
	_, err = session.DiagnosticsAt(wolfURI, 2)
	require.NoError(t, err)
	require.NoError(t, session.End())
}

func TestDeeplyNestedMessagesAreRefused(t *testing.T) {
	limits := immediate()
	limits.MaxNestingDepth = 8
	session := start(t, newServer(t, lsp.Options{Limits: limits}))
	_, err := session.Initialize(nil)
	require.NoError(t, err)

	nested := func(depth int) any {
		var value any = "leaf \"[[[[[[[[[[[[\" is text, not structure"
		for range depth - 2 {
			value = []any{value}
		}
		return map[string]any{"deep": value}
	}
	_, err = session.Call("test/unknown", nested(8))
	assert.Equal(t, int(lsp.CodeMethodNotFound), responseError(t, err).Code, "eight levels are within the limit")
	_, err = session.Call("test/unknown", nested(9))
	failure := responseError(t, err)
	assert.Equal(t, int(lsp.CodeInvalidRequest), failure.Code)
	assert.Contains(t, failure.Message, "nests 9 levels deep, over the limit of 8")
}

func TestOpenDocumentsAreBounded(t *testing.T) {
	limits := immediate()
	limits.MaxOpenDocuments = 2
	limits.MaxURIBytes = 40
	session := start(t, newServer(t, lsp.Options{Profile: exampleProfile(t), Limits: limits}))
	_, err := session.Initialize(nil)
	require.NoError(t, err)

	exact := "uzirworld-script:/" + strings.Repeat("a", 22)
	require.Len(t, exact, 40)
	require.NoError(t, session.Open(exact, 1, "return ("))
	require.NoError(t, session.Open(exact+"b", 1, "return ("))
	require.NoError(t, session.Open(wolfURI, 1, "return ("))
	require.NoError(t, session.Open(bearURI, 1, "return ("))
	_, err = session.Call("textDocument/hover", lsptest.Position(bearURI, 0, 0))
	assert.Contains(t, responseError(t, err).Message, "is not open")

	// Closing one makes room again.
	require.NoError(t, session.CloseDocument(wolfURI))
	require.NoError(t, session.Open(bearURI, 1, "return ("))
	_, err = session.DiagnosticsAt(bearURI, 1)
	require.NoError(t, err)
	require.NoError(t, session.End())

	rejections := showMessages(t, session.Received())
	require.Len(t, rejections, 2)
	assert.Contains(t, rejections[0], "the URI is 41 bytes, over the limit of 40 bytes")
	assert.Contains(t, rejections[1], "2 documents are open, which is the limit")
	assert.Len(t, publications(t, session.Received(), exact), 1)
}

func TestTextOverTheSourceLimitIsNeverAnalyzedOrLeftStale(t *testing.T) {
	limits := immediate()
	limits.MaxSourceBytes = 64
	session := start(t, newServer(t, lsp.Options{Limits: limits}))
	_, err := session.Initialize(nil)
	require.NoError(t, err)

	fits := "local value = math.pi" + strings.Repeat(" ", 64-len("local value = math.pi"))
	require.Len(t, fits, 64)
	require.NoError(t, session.Open(wolfURI, 1, fits))
	published, err := session.DiagnosticsAt(wolfURI, 1)
	require.NoError(t, err)
	assert.Empty(t, published.Diagnostics, "text of exactly the limit is analyzed")
	hover, err := session.Call("textDocument/hover", lsptest.Position(wolfURI, 0, 16))
	require.NoError(t, err)
	require.NotEqual(t, "null", string(hover))

	require.NoError(t, session.Change(wolfURI, 2, fits+" "))
	published, err = session.DiagnosticsAt(wolfURI, 2)
	require.NoError(t, err)
	assert.Equal(t, []string{encode(t, analysis.SourceLimitDiagnostic(64, 65))}, rawStrings(published.Diagnostics))
	// Nothing of the earlier, smaller text answers for the oversize one.
	for _, method := range []string{"textDocument/hover", "textDocument/completion", "textDocument/signatureHelp"} {
		result, err := session.Call(method, lsptest.Position(wolfURI, 0, 16))
		require.NoError(t, err)
		assert.Equal(t, "null", string(result), method)
	}
	// A context push does not bring the text back either.
	require.NoError(t, session.SetContext(wolfURI, json.RawMessage(`{"schema_version": 1, "conditions": {"kind": "npc"}}`)))
	published, err = session.DiagnosticsAt(wolfURI, 2)
	require.NoError(t, err)
	assert.Equal(t, []string{"source-limit"}, diagnosticCodes(t, published))

	require.NoError(t, session.Change(wolfURI, 3, fits))
	published, err = session.DiagnosticsAt(wolfURI, 3)
	require.NoError(t, err)
	assert.Empty(t, published.Diagnostics)
	require.NoError(t, session.End())
}

func TestTheProfileLowersTheSourceLimit(t *testing.T) {
	profile, err := analysis.LoadProfile([]byte(`{"schema_version": 1, "compile": {"reserved_global": false, "max_source_bytes": 32}}`))
	require.NoError(t, err)
	session := start(t, newServer(t, lsp.Options{Profile: profile, Limits: immediate()}))
	_, err = session.Initialize(nil)
	require.NoError(t, err)
	require.NoError(t, session.Open(wolfURI, 1, strings.Repeat(" ", 33)))
	published, err := session.DiagnosticsAt(wolfURI, 1)
	require.NoError(t, err)
	assert.Equal(t, []string{encode(t, analysis.SourceLimitDiagnostic(32, 33))}, rawStrings(published.Diagnostics))
}

func TestRetainedTextIsBoundedAcrossDocuments(t *testing.T) {
	limits := immediate()
	limits.MaxOpenBytes = 100
	session := start(t, newServer(t, lsp.Options{Limits: limits}))
	_, err := session.Initialize(nil)
	require.NoError(t, err)
	text := func(size int) string { return "return 1" + strings.Repeat(" ", size-len("return 1")) }

	require.NoError(t, session.Open(wolfURI, 1, text(60)))
	require.NoError(t, session.Open(bearURI, 1, text(40)))
	published, err := session.DiagnosticsAt(bearURI, 1)
	require.NoError(t, err)
	assert.Empty(t, published.Diagnostics, "the two texts fill the budget exactly")

	require.NoError(t, session.Change(bearURI, 2, text(41)))
	published, err = session.DiagnosticsAt(bearURI, 2)
	require.NoError(t, err)
	require.Equal(t, []string{"source-limit"}, diagnosticCodes(t, published))
	assert.JSONEq(t, `{"limit": 40, "actual": 41}`, string(mustField(t, published.Diagnostics[0], "data")))
	assert.Contains(t, string(mustField(t, published.Diagnostics[0], "message")), "40 bytes left of the 100 bytes")
	hover, err := session.Call("textDocument/hover", lsptest.Position(bearURI, 0, 0))
	require.NoError(t, err)
	assert.Equal(t, "null", string(hover))

	// The text that did not fit holds no budget, and closing the other
	// document returns its share.
	require.NoError(t, session.CloseDocument(wolfURI))
	require.NoError(t, session.Change(bearURI, 3, text(100)))
	published, err = session.DiagnosticsAt(bearURI, 3)
	require.NoError(t, err)
	assert.Empty(t, published.Diagnostics)
	require.NoError(t, session.End())
}

func TestCompletionListsAreCutAndMarkedIncomplete(t *testing.T) {
	source, position := cursor(t, wolfURI, "local value = ▮")

	limits := immediate()
	limits.MaxCompletionItems = 3
	counted := start(t, newServer(t, lsp.Options{Limits: limits}))
	_, err := counted.Initialize(nil)
	require.NoError(t, err)
	require.NoError(t, counted.Open(wolfURI, 1, source))
	result, err := counted.Call("textDocument/completion", position)
	require.NoError(t, err)
	assert.Len(t, completionLabels(t, result), 3)
	assert.Contains(t, string(result), `"isIncomplete":true`)

	full := start(t, newServer(t, lsp.Options{Limits: immediate()}))
	_, err = full.Initialize(nil)
	require.NoError(t, err)
	require.NoError(t, full.Open(wolfURI, 1, source))
	everything, err := full.Call("textDocument/completion", position)
	require.NoError(t, err)
	require.Contains(t, string(everything), `"isIncomplete":false`)
	require.Greater(t, len(everything), 2048)

	limits = immediate()
	limits.MaxResultBytes = 2048
	sized := start(t, newServer(t, lsp.Options{Limits: limits}))
	_, err = sized.Initialize(nil)
	require.NoError(t, err)
	require.NoError(t, sized.Open(wolfURI, 1, source))
	result, err = sized.Call("textDocument/completion", position)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(result), 2048)
	assert.Contains(t, string(result), `"isIncomplete":true`)
	labels := completionLabels(t, result)
	require.NotEmpty(t, labels)
	assert.Equal(t, completionLabels(t, everything)[:len(labels)], labels, "the cut list is a prefix of the full one")
}

func TestAResultOverTheByteLimitFails(t *testing.T) {
	limits := immediate()
	limits.MaxResultBytes = 16
	server, err := lsp.NewServerWithRequest(lsp.Options{Limits: limits}, "test/echo", func(_ context.Context, params json.RawMessage) (any, error) {
		var text string
		return text, json.Unmarshal(params, &struct{ Text *string }{&text})
	})
	require.NoError(t, err)
	session := start(t, server)
	_, err = session.Initialize(nil)
	require.NoError(t, err)

	result, err := session.Call("test/echo", map[string]string{"text": strings.Repeat("a", 14)})
	require.NoError(t, err)
	assert.Len(t, result, 16)
	_, err = session.Call("test/echo", map[string]string{"text": strings.Repeat("a", 15)})
	failure := responseError(t, err)
	assert.Equal(t, int(lsp.CodeRequestFailed), failure.Code)
	assert.JSONEq(t, `{"limit": "result-bytes", "maximum": 16}`, string(failure.Data))
}

func TestPublishedDiagnosticsAreCutWithAWarning(t *testing.T) {
	var body strings.Builder
	for index := range 6 {
		fmt.Fprintf(&body, "ctx.player.bag:take(items.nope%d, 1)\n", index)
	}
	source := optionHook(body.String() + "return pages.thanks")
	all := diagnose(t, exampleContextJSON(t), source).Diagnostics
	require.Len(t, all, 6)

	publish := func(t *testing.T, limits lsp.Limits) lsptest.Published {
		limits.DiagnosticDelay = -1
		session := start(t, newServer(t, lsp.Options{Profile: exampleProfile(t), Limits: limits}))
		_, err := session.Initialize(snippetClient(exampleContextJSON(t)))
		require.NoError(t, err)
		require.NoError(t, session.Open(wolfURI, 1, source))
		published, err := session.DiagnosticsAt(wolfURI, 1)
		require.NoError(t, err)
		return published
	}

	exact := publish(t, lsp.Limits{MaxDiagnostics: 6})
	assert.Equal(t, encodedDiagnostics(t, all), rawStrings(exact.Diagnostics), "a set of exactly the limit is published whole")

	cut := publish(t, lsp.Limits{MaxDiagnostics: 5})
	require.Len(t, cut.Diagnostics, 5)
	assert.JSONEq(t, `{
		"range": {"start": {"line": 0, "character": 0}, "end": {"line": 0, "character": 0}},
		"severity": 2, "code": "analysis-limit", "source": "luascript",
		"message": "diagnostics are incomplete: the diagnostics budget of 5 is exhausted",
		"data": {"limit": "diagnostics", "maximum": 5}
	}`, string(cut.Diagnostics[0]))
	assert.Equal(t, encodedDiagnostics(t, all[:4]), rawStrings(cut.Diagnostics[1:]), "the first findings in published order are kept")

	sized := publish(t, lsp.Limits{MaxResultBytes: 1200})
	require.NotEmpty(t, sized.Diagnostics)
	require.Less(t, len(sized.Diagnostics), 6)
	assert.JSONEq(t, `{"limit": "result-bytes", "maximum": 1200}`, string(mustField(t, sized.Diagnostics[0], "data")))
	assert.Equal(t, encodedDiagnostics(t, all[:len(sized.Diagnostics)-1]), rawStrings(sized.Diagnostics[1:]))
}

func TestAnExhaustedAnalysisBudgetIsPublished(t *testing.T) {
	limits := immediate()
	limits.Semantic = analysis.SemanticOptions{MaxSteps: 1}
	session := start(t, newServer(t, lsp.Options{Profile: exampleProfile(t), Limits: limits}))
	_, err := session.Initialize(snippetClient(exampleContextJSON(t)))
	require.NoError(t, err)
	source, position := cursor(t, wolfURI, optionHook("local bag = ctx.player.bag\nbag:take(items.pelt, 1)\nlocal value = ▮\nreturn pages.thanks"))
	require.NoError(t, session.Open(wolfURI, 1, source))
	published, err := session.DiagnosticsAt(wolfURI, 1)
	require.NoError(t, err)
	assert.Contains(t, diagnosticCodes(t, published), "analysis-limit")
	result, err := session.Call("textDocument/completion", position)
	require.NoError(t, err)
	assert.Contains(t, string(result), `"isIncomplete":true`)
}

func TestCancellationMatchesTheValueOfAnID(t *testing.T) {
	session, blocker := startBlocking(t, lsp.Limits{MaxWorkers: 1})
	request := func(id string) []byte {
		return fmt.Appendf(nil, `{"jsonrpc":"2.0","id":%s,"method":%q,"params":{}}`, id, blockMethod)
	}
	cancel := func(id string) []byte {
		return fmt.Appendf(nil, `{"jsonrpc":"2.0","method":"$/cancelRequest","params":{"id":%s}}`, id)
	}
	canceled := func(id string) {
		t.Helper()
		answer, err := session.AwaitMessage("the cancellation of "+id, func(message lsptest.Message) bool { return message.IsResponse() })
		require.NoError(t, err)
		assert.Equal(t, id, string(answer.ID), "the response echoes the id as the request spelled it")
		require.NotNil(t, answer.Error)
		assert.Equal(t, int(lsp.CodeRequestCancelled), answer.Error.Code)
	}

	require.NoError(t, session.WriteMessage(request(`"job-1"`)))
	<-blocker.started
	// The same string under another spelling is the same request.
	require.NoError(t, session.WriteMessage(request(`"job\u002d1"`)))
	duplicate, err := session.AwaitMessage("the refusal", func(message lsptest.Message) bool { return message.IsResponse() })
	require.NoError(t, err)
	assert.Equal(t, int(lsp.CodeInvalidRequest), duplicate.Error.Code)
	require.NoError(t, session.WriteMessage(cancel(`"job\u002d1"`)))
	canceled(`"job-1"`)

	// So is the same number, and a number is never a string.
	require.NoError(t, session.WriteMessage(request(`7`)))
	<-blocker.started
	require.NoError(t, session.WriteMessage(cancel(`"7"`)))
	require.NoError(t, session.WriteMessage(cancel(`7.0`)))
	canceled(`7`)
	require.NoError(t, session.WriteMessage(request(`2.5e1`)))
	<-blocker.started
	require.NoError(t, session.WriteMessage(cancel(`25`)))
	require.NoError(t, session.WriteMessage(cancel(`25.0`)))
	canceled(`2.5e1`)
	require.NoError(t, session.WriteMessage(request(`-0`)))
	<-blocker.started
	require.NoError(t, session.WriteMessage(cancel(`0.0`)))
	canceled(`-0`)
	require.NoError(t, session.End())
	assertOneResponseEach(t, session.Received())
}

func TestAPublicationThatCannotFitIsNotSent(t *testing.T) {
	limits := immediate()
	limits.MaxResultBytes = 16
	session := start(t, newServer(t, lsp.Options{Limits: limits}))
	_, err := session.Initialize(nil)
	require.NoError(t, err)
	require.NoError(t, session.Open(wolfURI, 1, "return 1"))
	require.NoError(t, session.End())

	assert.Empty(t, publications(t, session.Received(), wolfURI))
	shown := showMessages(t, session.Received())
	require.Len(t, shown, 1)
	assert.Contains(t, shown[0], "over the limit of 16 bytes")
}
