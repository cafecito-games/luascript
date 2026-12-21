package lsp_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/analysis"
	"github.com/cafecito-games/luascript/pkg/lsp"
	"github.com/cafecito-games/luascript/pkg/lsp/lsptest"
)

// diagnose is the diagnostic pass a Go host runs for the same inputs.
func diagnose(t testing.TB, contextJSON json.RawMessage, source string) *analysis.Diagnosis {
	t.Helper()
	documentContext, err := exampleProfile(t).LoadContext(contextJSON)
	require.NoError(t, err)
	diagnosis, err := analysis.Diagnose([]byte(source), documentContext, analysis.DiagnoseOptions{})
	require.NoError(t, err)
	return diagnosis
}

func encode(t testing.TB, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	require.NoError(t, err)
	return string(encoded)
}

func rawStrings(raw []json.RawMessage) []string {
	texts := make([]string, len(raw))
	for index, message := range raw {
		texts[index] = string(message)
	}
	return texts
}

func encodedDiagnostics(t testing.TB, diagnostics []analysis.Diagnostic) []string {
	t.Helper()
	texts := make([]string, len(diagnostics))
	for index, diagnostic := range diagnostics {
		texts[index] = encode(t, diagnostic)
	}
	return texts
}

func TestTwoVirtualDocumentsKeepTheirOwnContext(t *testing.T) {
	session := startExample(t)
	source := optionHook(takePelt)
	completing, position := cursor(t, bearURI, optionHook("ctx.player.bag:take(▮"))

	require.NoError(t, session.Open(wolfURI, 1, source))
	require.NoError(t, session.Open(bearURI, 1, completing))
	published, err := session.DiagnosticsAt(wolfURI, 1)
	require.NoError(t, err)
	assert.Empty(t, published.Diagnostics)
	_, err = session.DiagnosticsAt(bearURI, 1)
	require.NoError(t, err)

	// Replacing the context of one document changes its diagnostics at the
	// same text version.
	require.NoError(t, session.SetContext(wolfURI, withoutItems(t)))
	published, err = session.DiagnosticsAt(wolfURI, 1)
	require.NoError(t, err)
	expected := diagnose(t, withoutItems(t), source)
	require.Equal(t, []string{"unknown-symbol"}, diagnosticCodes(t, published))
	assert.Equal(t, encodedDiagnostics(t, expected.Diagnostics), rawStrings(published.Diagnostics))

	// The other document still has its own items.
	result, err := session.Call("textDocument/completion", position)
	require.NoError(t, err)
	assert.Equal(t, "items.pelt", completionLabels(t, result)[0])

	// An identical push changes nothing and is not published again.
	require.NoError(t, session.SetContext(wolfURI, withoutItems(t)))

	// Closing clears the findings and drops the context.
	require.NoError(t, session.CloseDocument(wolfURI))
	published, err = session.Diagnostics(wolfURI)
	require.NoError(t, err)
	assert.Nil(t, published.Version)
	assert.Empty(t, published.Diagnostics)

	require.NoError(t, session.Open(wolfURI, 1, source))
	published, err = session.DiagnosticsAt(wolfURI, 1)
	require.NoError(t, err)
	assert.Empty(t, published.Diagnostics, "a reopened document starts from the default context")

	require.NoError(t, session.End())
	wolf := publications(t, session.Received(), wolfURI)
	require.Len(t, wolf, 4, "open, context change, close, reopen")
	assert.Len(t, publications(t, session.Received(), bearURI), 1, "nothing about the other document was republished")
}

func TestDiagnosticsFollowEditsAndClearOnRepair(t *testing.T) {
	session := startExample(t)
	broken := optionHook("ctx.player.bag:take(items.pelte, 1)\nreturn pages.thanks")

	require.NoError(t, session.Open(wolfURI, 1, broken))
	published, err := session.DiagnosticsAt(wolfURI, 1)
	require.NoError(t, err)
	assert.Equal(t, encodedDiagnostics(t, diagnose(t, exampleContextJSON(t), broken).Diagnostics), rawStrings(published.Diagnostics))
	require.Len(t, published.Diagnostics, 1)
	assert.JSONEq(t, `{"set": "items", "name": "pelte", "suggestion": "pelt"}`,
		string(mustField(t, published.Diagnostics[0], "data")))

	require.NoError(t, session.Change(wolfURI, 2, optionHook(takePelt)))
	published, err = session.DiagnosticsAt(wolfURI, 2)
	require.NoError(t, err)
	assert.Empty(t, published.Diagnostics)
	assert.NotNil(t, published.Diagnostics, "a repaired document publishes an empty array, not null")
	require.NoError(t, session.End())
}

func mustField(t testing.TB, object json.RawMessage, name string) json.RawMessage {
	t.Helper()
	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(object, &fields))
	require.Contains(t, fields, name)
	return fields[name]
}

func TestRelatedInformationCarriesTheDocumentURI(t *testing.T) {
	source := "local npc = {}\nlocal function drain(bag)\nbag:take(items.pelt, 1)\nend\n" +
		"function npc.on_notice(ctx)\ndrain(ctx.player.bag)\nend\nreturn npc"
	expected := diagnose(t, exampleContextJSON(t), source)
	require.Len(t, expected.Diagnostics, 1)
	require.Equal(t, analysis.CodeForbiddenEffect, expected.Diagnostics[0].Code)
	require.NotEmpty(t, expected.Diagnostics[0].Related)

	plain := startExample(t)
	require.NoError(t, plain.Open(wolfURI, 1, source))
	published, err := plain.DiagnosticsAt(wolfURI, 1)
	require.NoError(t, err)
	assert.Equal(t, encodedDiagnostics(t, expected.Diagnostics), rawStrings(published.Diagnostics),
		"without the capability a diagnostic is exactly what the analysis encodes")

	params := snippetClient(exampleContextJSON(t))
	params["capabilities"].(map[string]any)["textDocument"].(map[string]any)["publishDiagnostics"] = map[string]any{"relatedInformation": true}
	related := start(t, newServer(t, exampleOptions(t)))
	_, err = related.Initialize(params)
	require.NoError(t, err)
	require.NoError(t, related.Open(wolfURI, 1, source))
	published, err = related.DiagnosticsAt(wolfURI, 1)
	require.NoError(t, err)
	require.Len(t, published.Diagnostics, 1)

	var places []map[string]any
	for _, place := range expected.Diagnostics[0].Related {
		places = append(places, map[string]any{
			"location": map[string]any{"uri": wolfURI, "range": place.Range},
			"message":  place.Message,
		})
	}
	assert.JSONEq(t, encode(t, places), string(mustField(t, published.Diagnostics[0], "relatedInformation")))
	withoutRelated := map[string]json.RawMessage{}
	require.NoError(t, json.Unmarshal(published.Diagnostics[0], &withoutRelated))
	delete(withoutRelated, "relatedInformation")
	assert.JSONEq(t, encode(t, expected.Diagnostics[0]), encode(t, withoutRelated))
}

func TestABurstOfEditsIsDiagnosedOnceAtTheLatestVersion(t *testing.T) {
	options := exampleOptions(t)
	options.Limits.DiagnosticDelay = time.Hour
	session := start(t, newServer(t, options))
	_, err := session.Initialize(snippetClient(exampleContextJSON(t)))
	require.NoError(t, err)

	require.NoError(t, session.Open(wolfURI, 1, "return ("))
	require.NoError(t, session.Change(wolfURI, 2, "return nope"))
	require.NoError(t, session.Change(wolfURI, 3, optionHook(takePelt)))
	require.NoError(t, session.SetContext(wolfURI, withoutItems(t)))
	require.NoError(t, session.Open(bearURI, 1, "return ("))
	require.NoError(t, session.CloseDocument(bearURI))
	require.NoError(t, session.End())

	wolf := publications(t, session.Received(), wolfURI)
	require.Len(t, wolf, 1)
	assert.Equal(t, 3, *wolf[0].Version)
	assert.Equal(t, []string{"unknown-symbol"}, diagnosticCodes(t, wolf[0]))
	bear := publications(t, session.Received(), bearURI)
	require.Len(t, bear, 1, "a document closed before its pass publishes only the clearing")
	assert.Nil(t, bear[0].Version)
}

func TestDiagnosticsAreDelayedButNeverStarved(t *testing.T) {
	options := exampleOptions(t)
	options.Limits.DiagnosticDelay = 40 * time.Millisecond
	session := start(t, newServer(t, options))
	_, err := session.Initialize(nil)
	require.NoError(t, err)

	began := time.Now()
	require.NoError(t, session.Open(wolfURI, 1, "return ("))
	_, err = session.DiagnosticsAt(wolfURI, 1)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, time.Since(began), 40*time.Millisecond)

	// Edits that keep arriving faster than the delay do not hold the
	// diagnostics back until they stop.
	const edits = 60
	for version := 2; version < 2+edits; version++ {
		require.NoError(t, session.Change(wolfURI, version, "return ("))
		time.Sleep(5 * time.Millisecond)
	}
	settled(t, session)
	intermediate := 0
	for _, published := range publications(t, session.Received(), wolfURI) {
		if *published.Version > 1 && *published.Version < 1+edits {
			intermediate++
		}
	}
	assert.Positive(t, intermediate, "nothing was published while the document kept changing")
	assert.Less(t, intermediate, edits/2, "and the edits of a burst were diagnosed together")
}

// lateSession analyzes the first version of a document and holds its
// publication back until the returned release function is called.
func lateSession(t *testing.T) (session *lsptest.Session, analyzed <-chan struct{}, release func()) {
	t.Helper()
	server := newServer(t, exampleOptions(t))
	reached := make(chan struct{})
	gate := make(chan struct{})
	held := false
	server.OnAnalyzed(func(uri string, version int) {
		if uri == wolfURI && version == 1 && !held {
			held = true
			close(reached)
			<-gate
		}
	})
	session = start(t, server)
	_, err := session.Initialize(snippetClient(exampleContextJSON(t)))
	require.NoError(t, err)
	require.NoError(t, session.Open(wolfURI, 1, "return ("))
	return session, reached, func() { close(gate) }
}

// settled returns once the server has handled every message sent so far,
// which it does in order.
func settled(t *testing.T, session *lsptest.Session) {
	t.Helper()
	_, err := session.Call("test/unknown", nil)
	require.Equal(t, int(lsp.CodeMethodNotFound), responseError(t, err).Code)
}

func TestLateDiagnosticsAreDiscardedAfterAnEdit(t *testing.T) {
	session, analyzed, release := lateSession(t)
	<-analyzed
	require.NoError(t, session.Change(wolfURI, 2, clean))
	settled(t, session)
	release()
	require.NoError(t, session.End())

	published := publications(t, session.Received(), wolfURI)
	require.Len(t, published, 1, "the pass over version 1 finished after version 2 arrived")
	assert.Equal(t, 2, *published[0].Version)
	assert.Empty(t, published[0].Diagnostics)
}

func TestLateDiagnosticsAreDiscardedAfterAContextReplacement(t *testing.T) {
	session, analyzed, release := lateSession(t)
	<-analyzed
	require.NoError(t, session.SetContext(wolfURI, withoutItems(t)))
	settled(t, session)
	release()
	require.NoError(t, session.End())
	assert.Len(t, publications(t, session.Received(), wolfURI), 1, "only the pass under the new context is published")
}

func TestLateDiagnosticsAreDiscardedAfterClose(t *testing.T) {
	session, analyzed, release := lateSession(t)
	<-analyzed
	require.NoError(t, session.CloseDocument(wolfURI))
	settled(t, session)
	release()
	require.NoError(t, session.End())

	published := publications(t, session.Received(), wolfURI)
	require.Len(t, published, 1)
	assert.Nil(t, published[0].Version, "the clearing is the last word on a closed document")
	assert.Empty(t, published[0].Diagnostics)
}

func TestLateDiagnosticsAreDiscardedAfterReopen(t *testing.T) {
	session, analyzed, release := lateSession(t)
	<-analyzed
	require.NoError(t, session.CloseDocument(wolfURI))
	// The reopened document reuses version 1, which only the open
	// generation tells from the first.
	require.NoError(t, session.Open(wolfURI, 1, clean))
	settled(t, session)
	release()
	require.NoError(t, session.End())

	published := publications(t, session.Received(), wolfURI)
	require.Len(t, published, 2)
	assert.Nil(t, published[0].Version)
	assert.Equal(t, 1, *published[1].Version)
	assert.Empty(t, published[1].Diagnostics, "the findings of the first open are never shown for the second")
}

func showMessages(t testing.TB, messages []lsptest.Message) []string {
	t.Helper()
	var texts []string
	for _, message := range messages {
		if message.Method != "window/showMessage" {
			continue
		}
		var params struct {
			Type    int    `json:"type"`
			Message string `json:"message"`
		}
		require.NoError(t, json.Unmarshal(message.Params, &params))
		require.Equal(t, 1, params.Type, "a rejection is shown as an error")
		texts = append(texts, params.Message)
	}
	return texts
}

func TestStaleAndPartialChangesAreRejected(t *testing.T) {
	session := startExample(t)
	require.NoError(t, session.Open(wolfURI, 5, clean))

	require.NoError(t, session.Change(wolfURI, 5, "return ("))
	require.NoError(t, session.Change(wolfURI, 4, "return ("))
	require.NoError(t, session.Notify("textDocument/didChange", map[string]any{
		"textDocument": map[string]any{"uri": wolfURI, "version": 6},
		"contentChanges": []any{map[string]any{
			"range": map[string]any{"start": map[string]any{"line": 0, "character": 0}, "end": map[string]any{"line": 0, "character": 1}},
			"text":  "(",
		}},
	}))
	require.NoError(t, session.Notify("textDocument/didChange", map[string]any{
		"textDocument":   map[string]any{"uri": wolfURI, "version": 6},
		"contentChanges": []any{map[string]any{}},
	}))
	require.NoError(t, session.Notify("textDocument/didChange", map[string]any{
		"textDocument": map[string]any{"uri": wolfURI}, "contentChanges": []any{map[string]any{"text": "("}},
	}))
	require.NoError(t, session.Notify("textDocument/didChange", map[string]any{
		"textDocument": map[string]any{"uri": wolfURI, "version": 6}, "contentChanges": []any{},
	}))
	require.NoError(t, session.Notify("textDocument/didChange", map[string]any{"textDocument": map[string]any{"uri": wolfURI, "version": 6}}))
	require.NoError(t, session.Change(bearURI, 1, "return ("))
	require.NoError(t, session.Open(wolfURI, 9, "return ("))
	require.NoError(t, session.CloseDocument(bearURI))
	// Every rejection left version 5 in place, so 6 is still the next one.
	require.NoError(t, session.Change(wolfURI, 6, clean+"\n"))
	require.NoError(t, session.End())

	published := publications(t, session.Received(), wolfURI)
	for _, publication := range published {
		assert.Empty(t, publication.Diagnostics, "no rejected text was ever analyzed")
	}
	assert.Equal(t, 6, *published[len(published)-1].Version)
	assert.Empty(t, publications(t, session.Received(), bearURI))

	rejections := showMessages(t, session.Received())
	require.Len(t, rejections, 10)
	assert.Contains(t, rejections[0], "version 5 of \""+wolfURI+"\" is not newer than version 5")
	assert.Contains(t, rejections[1], "version 4")
	assert.Contains(t, rejections[2], "ranged changes")
	assert.Contains(t, rejections[3], "has no text")
	assert.Contains(t, rejections[4], "uri and version")
	assert.Contains(t, rejections[5], "carries no text")
	assert.Contains(t, rejections[6], "carries no text")
	assert.Contains(t, rejections[7], "\""+bearURI+"\" is not open")
	assert.Contains(t, rejections[8], "is already open")
	assert.Contains(t, rejections[9], "\""+bearURI+"\" is not open")
	for _, rejection := range rejections {
		assert.True(t, strings.HasPrefix(rejection, "textDocument/"), rejection)
	}
}

func TestAChangeWithSeveralFullTextsKeepsTheLast(t *testing.T) {
	session := startExample(t)
	require.NoError(t, session.Open(wolfURI, 1, "return ("))
	require.NoError(t, session.Notify("textDocument/didChange", map[string]any{
		"textDocument":   map[string]any{"uri": wolfURI, "version": 2},
		"contentChanges": []any{map[string]any{"text": "return (("}, map[string]any{"text": clean}},
	}))
	published, err := session.DiagnosticsAt(wolfURI, 2)
	require.NoError(t, err)
	assert.Empty(t, published.Diagnostics)
}

func TestAnInvalidContextPushKeepsTheLastValidContext(t *testing.T) {
	session := startExample(t)
	source := optionHook(takePelt)
	require.NoError(t, session.Open(wolfURI, 1, source))
	require.NoError(t, session.Open(bearURI, 1, source))
	published, err := session.DiagnosticsAt(wolfURI, 1)
	require.NoError(t, err)
	require.Empty(t, published.Diagnostics)
	require.NoError(t, session.SetContext(wolfURI, withoutItems(t)))
	published, err = session.DiagnosticsAt(wolfURI, 1)
	require.NoError(t, err)
	require.Equal(t, []string{"unknown-symbol"}, diagnosticCodes(t, published))

	invalid := []json.RawMessage{
		json.RawMessage(`{"schema_version": 2}`),
		json.RawMessage(`{"schema_version": 1, "symbols": {"weapons": []}}`),
		json.RawMessage(`{"schema_version": 1, "conditions": {"kind": "npc", "kind": "item"}}`),
		json.RawMessage(`{"schema_version": 1, "extra": true}`),
		json.RawMessage(`"npc"`),
		json.RawMessage(`null`),
	}
	for _, pushed := range invalid {
		require.NoError(t, session.SetContext(wolfURI, pushed))
	}
	require.NoError(t, session.Notify(lsp.MethodSetDocumentContext, map[string]any{"uri": wolfURI}))
	require.NoError(t, session.Notify(lsp.MethodSetDocumentContext, map[string]any{"context": exampleContextJSON(t)}))
	require.NoError(t, session.SetContext("uzirworld-script:/never-opened", exampleContextJSON(t)))

	// The document still answers from the last valid context: no items.
	completing, position := cursor(t, wolfURI, optionHook("ctx.player.bag:take(▮"))
	require.NoError(t, session.Change(wolfURI, 2, completing))
	result, err := session.Call("textDocument/completion", position)
	require.NoError(t, err)
	assert.NotContains(t, completionLabels(t, result), "items.pelt")
	require.NoError(t, session.End())

	rejections := showMessages(t, session.Received())
	require.Len(t, rejections, len(invalid)+3)
	for _, rejection := range rejections[:len(invalid)] {
		assert.Contains(t, rejection, lsp.MethodSetDocumentContext+" rejected")
		assert.Contains(t, rejection, "the previous one stays in effect")
		assert.Contains(t, rejection, "supported context versions: [1]")
	}
	assert.Contains(t, rejections[0], "$.schema_version")
	assert.Contains(t, rejections[1], "$.symbols.weapons")
	assert.Contains(t, rejections[len(invalid)], "has no context")
	assert.Contains(t, rejections[len(invalid)+1], "need a uri")
	assert.Contains(t, rejections[len(invalid)+2], "\"uzirworld-script:/never-opened\" is not open")

	assert.Len(t, publications(t, session.Received(), bearURI), 1, "the other document was left alone")
	wolf := publications(t, session.Received(), wolfURI)
	require.Len(t, wolf, 3, "open, the valid push and the edit: no invalid push published anything")
}

func TestAShownRejectionIsBounded(t *testing.T) {
	options := exampleOptions(t)
	options.Limits.MaxURIBytes = 1 << 16
	session := start(t, newServer(t, options))
	_, err := session.Initialize(nil)
	require.NoError(t, err)
	long := "uzirworld-script:/" + strings.Repeat("é", 20000)
	require.NoError(t, session.SetContext(long, exampleContextJSON(t)))
	require.NoError(t, session.End())

	rejections := showMessages(t, session.Received())
	require.Len(t, rejections, 1)
	assert.LessOrEqual(t, len(rejections[0]), lsp.MaxShowMessageBytes)
	assert.True(t, strings.HasSuffix(rejections[0], "…"))
	assert.True(t, json.Valid([]byte(encode(t, rejections[0]))))
}

func TestReturnedFunctionFieldsChangeForOneDocumentAtTheSameVersion(t *testing.T) {
	profile, err := analysis.LoadProfile([]byte(`{
		"schema_version":1,
		"types":{"Context":{},"Args":{}},
		"chunk":{"returns":"function","entry":{
			"params":[{"name":"ctx","type":"Context"},{"name":"args","type":"Args"}],
			"returns":["integer"]
		}}
	}`))
	require.NoError(t, err)
	session := start(t, newServer(t, lsp.Options{Profile: profile, Limits: immediate()}))
	_, err = session.Initialize(snippetClient(json.RawMessage(`{"schema_version":1,"fields":{"Args":{"threshold":{"type":"integer"}}}}`)))
	require.NoError(t, err)

	const marked = "return function(world, params) return params.▮threshold end"
	check := func(uri, field string) {
		_, position := cursor(t, uri, marked)
		result, err := session.Call("textDocument/completion", position)
		require.NoError(t, err)
		assert.Equal(t, []string{field}, completionLabels(t, result))
	}
	for _, uri := range []string{wolfURI, bearURI} {
		source, _ := cursor(t, uri, marked)
		require.NoError(t, session.Open(uri, 7, source))
		published, err := session.DiagnosticsAt(uri, 7)
		require.NoError(t, err)
		assert.Empty(t, published.Diagnostics)
		check(uri, "threshold")
	}
	require.NoError(t, session.SetContext(wolfURI, json.RawMessage(`{"schema_version":1,"fields":{"Args":{"distance":{"type":"integer"}}}}`)))
	published, err := session.DiagnosticsAt(wolfURI, 7)
	require.NoError(t, err)
	assert.Equal(t, []string{"unknown-member"}, diagnosticCodes(t, published))
	check(wolfURI, "distance")
	check(bearURI, "threshold")
	require.NoError(t, session.End())
	assert.Len(t, publications(t, session.Received(), bearURI), 1)
}

func TestChangingContextReselectsAnEntryVariant(t *testing.T) {
	profile, err := analysis.LoadProfile([]byte(`{
		"schema_version":1,
		"globals":{"mutate":{"type":{"function":{}},"effects":["mutates-player"]}},
		"chunk":{"returns":"module","entry_variants":{"on_used":[
			{"when":{"kind":{"in":["item"]}},"returns":["boolean"]},
			{"when":{"kind":{"in":["shared"]}},"returns":["integer"],"forbid_effects":["mutates-player"]}
		]}}
	}`))
	require.NoError(t, err)
	session := start(t, newServer(t, lsp.Options{Profile: profile, Limits: immediate()}))
	item := json.RawMessage(`{"schema_version":1,"conditions":{"kind":"item"}}`)
	_, err = session.Initialize(snippetClient(item))
	require.NoError(t, err)
	const source = "local m = {}\nfunction m.on_used() mutate() return true end\nreturn m"
	require.NoError(t, session.Open(wolfURI, 1, source))
	check := func(codes ...string) {
		t.Helper()
		published, err := session.DiagnosticsAt(wolfURI, 1)
		require.NoError(t, err)
		assert.Equal(t, append([]string{}, codes...), diagnosticCodes(t, published))
	}
	check()
	require.NoError(t, session.SetContext(wolfURI, json.RawMessage(`{"schema_version":1,"conditions":{"kind":"shared"}}`)))
	check("forbidden-effect", "return-type")
	require.NoError(t, session.SetContext(wolfURI, json.RawMessage(`{"schema_version":1}`)))
	check("unavailable")
	require.NoError(t, session.SetContext(wolfURI, item))
	check()
	require.NoError(t, session.End())
}

func TestKeyedQueriesRefreshForOneDocumentAtTheSameVersion(t *testing.T) {
	profile, err := analysis.LoadProfile([]byte(`{
		"schema_version":1,
		"key_sets":{"private":{"fallback":"closed"}},
		"globals":{
			"get":{"type":{"function":{
				"params":[{"name":"k","type":{"key":"private"}}],
				"returns":[{"optional":{"value_of":"k"}}]
			}}},
			"set":{"type":{"function":{
				"params":[{"name":"k","type":{"key":"private"}},{"name":"v","type":{"value_of":"k"}}]
			}}}
		}
	}`))
	require.NoError(t, err)
	session := start(t, newServer(t, lsp.Options{Profile: profile, Limits: immediate()}))
	_, err = session.Initialize(snippetClient(json.RawMessage(`{"schema_version":1,"keys":{"private":{"steps":"integer"}}}`)))
	require.NoError(t, err)

	const marked = `local n = get("st▮eps"); set("steps", 2); return n`
	check := func(uri, valueType string, choices ...string) {
		t.Helper()
		_, position := cursor(t, uri, marked)
		items, err := session.Call("textDocument/completion", position)
		require.NoError(t, err)
		assert.Equal(t, choices, completionLabels(t, items))
		_, name := cursor(t, uri, strings.Replace(marked, "▮", "", 1)+"▮")
		hover, err := session.Call("textDocument/hover", name)
		require.NoError(t, err)
		assert.Contains(t, string(hover), "optional("+valueType+")")
	}
	for _, uri := range []string{wolfURI, bearURI} {
		source, _ := cursor(t, uri, marked)
		require.NoError(t, session.Open(uri, 7, source))
		published, err := session.DiagnosticsAt(uri, 7)
		require.NoError(t, err)
		assert.Empty(t, published.Diagnostics)
		check(uri, "integer", `"steps"`)
	}
	require.NoError(t, session.SetContext(wolfURI, json.RawMessage(`{"schema_version":1,"keys":{"private":{"steps":"boolean","active":"string"}}}`)))
	published, err := session.DiagnosticsAt(wolfURI, 7)
	require.NoError(t, err)
	assert.Equal(t, []string{"argument-type"}, diagnosticCodes(t, published))
	check(wolfURI, "boolean", `"active"`, `"steps"`)

	require.NoError(t, session.SetContext(wolfURI, json.RawMessage(`{"schema_version":1,"keys":{"private":{"steps":"Missing"}}}`)))
	check(wolfURI, "boolean", `"active"`, `"steps"`)
	check(bearURI, "integer", `"steps"`)
	require.NoError(t, session.End())
	rejections := showMessages(t, session.Received())
	require.Len(t, rejections, 1)
	assert.Contains(t, rejections[0], "$.keys.private.steps")
	assert.Len(t, publications(t, session.Received(), wolfURI), 2)
	assert.Len(t, publications(t, session.Received(), bearURI), 1)
}

func TestHostContextsAreSelectedBeforeTheFirstSnapshot(t *testing.T) {
	options := exampleOptions(t)
	var wolf analysis.DocumentContext
	require.NoError(t, json.Unmarshal(exampleContextJSON(t), &wolf))
	options.DocumentContexts = map[string]analysis.DocumentContext{wolfURI: wolf}
	server := newServer(t, options)
	delete(options.DocumentContexts, wolfURI)
	delete(wolf.Symbols, "items")

	session := start(t, server)
	_, err := session.Initialize(snippetClient(withoutItems(t)))
	require.NoError(t, err)
	source := optionHook(takePelt)
	require.NoError(t, session.Open(wolfURI, 1, source))
	require.NoError(t, session.Open(bearURI, 1, source))
	published, err := session.DiagnosticsAt(wolfURI, 1)
	require.NoError(t, err)
	require.Empty(t, published.Diagnostics)
	published, err = session.DiagnosticsAt(bearURI, 1)
	require.NoError(t, err)
	require.Equal(t, []string{"unknown-symbol"}, diagnosticCodes(t, published))

	require.NoError(t, session.SetContext(wolfURI, withoutItems(t)))
	published, err = session.DiagnosticsAt(wolfURI, 1)
	require.NoError(t, err)
	require.Equal(t, []string{"unknown-symbol"}, diagnosticCodes(t, published))
	require.NoError(t, session.CloseDocument(wolfURI))
	closed, err := session.Diagnostics(wolfURI)
	require.NoError(t, err)
	require.Nil(t, closed.Version)
	require.NoError(t, session.Open(wolfURI, 1, source))
	published, err = session.DiagnosticsAt(wolfURI, 1)
	require.NoError(t, err)
	require.Empty(t, published.Diagnostics)
}

func TestInvalidHostContextsRejectServerConstruction(t *testing.T) {
	options := exampleOptions(t)
	options.DocumentContexts = map[string]analysis.DocumentContext{wolfURI: {}, bearURI: {}}
	server, err := lsp.NewServer(options)
	require.Nil(t, server)
	require.ErrorContains(t, err, bearURI)
	require.ErrorContains(t, err, "schema_version")

	for _, uri := range []string{"", "\xff", "luascript-api:/reserved", strings.Repeat("x", lsp.DefaultLimits().MaxURIBytes+1)} {
		options.DocumentContexts = map[string]analysis.DocumentContext{uri: analysis.EmptyDocumentContext()}
		server, err := lsp.NewServer(options)
		require.Nil(t, server)
		require.ErrorContains(t, err, "URI")
	}
}
